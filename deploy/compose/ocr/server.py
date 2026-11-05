"""Минимальный OCR HTTP-сервис: PaddleOCR (ru/en) + Tesseract-fallback (kaz)
+ растеризация PDF/TIFF (PyMuPDF/Pillow) с извлечением текстового слоя.

Контракт (клиенты: internal/modules/ocr/infrastructure/{paddle,tesseract,rasterizer}.go;
CI-заглушка: cmd/devmock):

  GET  /health -> {"status": "ok"}

  POST /rasterize
       {"file_b64": "<base64 оригинала>", "content_type": "application/pdf"|"image/tiff"|...,
        "dpi": 300, "first_page": 1, "last_page": 4}
       -> {"page_count": N, "dpi": 300,
           "pages": [{"page": 1, "png_b64": "<base64 png>", "width": W, "height": H,
                      "text_layer": {"text": str, "chars": int,
                                     "lines": [{"text": str, "bbox": [x, y, w, h]}]} | null}]}
       Страницы 1-based; last_page обрезается до page_count; не более MAX_PAGES_PER_CALL
       страниц за вызов. bbox — в пикселях отрисованного PNG. text_layer только для PDF
       (порог «born-digital» применяет Go: OCR_TEXT_LAYER_MIN_CHARS). DPI по умолчанию —
       env OCR_RASTER_DPI (300), ограничен 72..600. Битый/зашифрованный файл -> 400.

  POST /predict {"image_b64": "<base64 одной страницы png/jpg>"} или {"image_url": "http://..."}
       Дополнительно: {"pdf_b64"|"image_b64" PDF/TIFF, "page": n, "dpi": 300} — сервис сам
       отрисует страницу n (оригинал + номер страницы; никогда не «весь файл на каждую страницу»).
       -> {"lines": [{"text", "bbox": [x,y,w,h], "confidence"}], "confidence": float,
           "text": str, "boxes": [[x1,y1,x2,y2]...], "lang": "rus"|"eng", "engine": "paddle"}
  POST /predict-tesseract?lang=kaz  (тот же вход)
       -> {"text": str, "boxes": [], "lang": "kaz", "engine": "tesseract-kaz"}

SLO: < 2 c/стр на 8 vCPU (план S11). Текст документа в логи НЕ пишется.
"""
from __future__ import annotations

import base64
import io
import logging
import os
import subprocess
import tempfile
import urllib.request
from pathlib import Path

from fastapi import FastAPI, HTTPException
from PIL import Image, ImageSequence

try:  # PyMuPDF >= 1.24 exposes `pymupdf`; older builds only `fitz`.
    import pymupdf as fitz  # type: ignore
except ImportError:  # pragma: no cover
    import fitz  # type: ignore

log = logging.getLogger("ocr")
logging.basicConfig(level=logging.INFO, format='{"level":"%(levelname)s","msg":"%(message)s"}')

app = FastAPI(title="docarchive-ocr")

MIN_DPI, MAX_DPI = 72, 600
MAX_PAGES_PER_CALL = 16


def _env_int(name: str, default: int) -> int:
    try:
        return int(os.environ.get(name, "") or default)
    except ValueError:
        return default


DEFAULT_DPI = _env_int("OCR_RASTER_DPI", 300)

_ocr_ru = None
_ocr_en = None


def _clamp_dpi(dpi) -> int:
    try:
        dpi = int(dpi or 0)
    except (TypeError, ValueError):
        dpi = 0
    if dpi <= 0:
        dpi = DEFAULT_DPI
    return max(MIN_DPI, min(MAX_DPI, dpi))


def _get_engine(lang: str):
    global _ocr_ru, _ocr_en
    try:
        from paddleocr import PaddleOCR
    except ImportError as exc:  # pragma: no cover
        raise RuntimeError("PaddleOCR не установлен в образе") from exc
    if lang.startswith("en"):
        if _ocr_en is None:
            _ocr_en = PaddleOCR(lang="en", show_log=False)
        return _ocr_en, "eng"
    if _ocr_ru is None:
        _ocr_ru = PaddleOCR(lang="ru", show_log=False)
    return _ocr_ru, "rus"


# ---------------------------------------------------------------- rasterisation


def _is_pdf(raw: bytes) -> bool:
    return raw[:5] == b"%PDF-"


def _is_tiff(raw: bytes) -> bool:
    return raw[:4] in (b"II*\x00", b"MM\x00*")


def _open_pdf(raw: bytes):
    try:
        doc = fitz.open(stream=raw, filetype="pdf")
    except Exception as exc:
        raise HTTPException(status_code=400, detail="unreadable pdf") from exc
    if doc.needs_pass:
        doc.close()
        raise HTTPException(status_code=400, detail="encrypted pdf")
    if doc.page_count <= 0:
        doc.close()
        raise HTTPException(status_code=400, detail="0-page pdf")
    return doc


def _png_bytes(img: Image.Image) -> bytes:
    buf = io.BytesIO()
    img.save(buf, format="PNG")
    return buf.getvalue()


def _pdf_text_layer(page, scale: float) -> dict:
    """Текст и боксы строк из текстового слоя страницы (слова сгруппированы
    по (block, line) PyMuPDF), координаты переведены в пиксели PNG."""
    words = page.get_text("words", sort=True)  # x0,y0,x1,y1,word,block,line,wno
    groups: dict[tuple[int, int], list] = {}
    order: list[tuple[int, int]] = []
    for w in words:
        key = (int(w[5]), int(w[6]))
        if key not in groups:
            groups[key] = []
            order.append(key)
        groups[key].append(w)
    lines = []
    for key in order:
        ws = groups[key]
        text = " ".join(str(w[4]) for w in ws).strip()
        if not text:
            continue
        x0 = min(w[0] for w in ws) * scale
        y0 = min(w[1] for w in ws) * scale
        x1 = max(w[2] for w in ws) * scale
        y1 = max(w[3] for w in ws) * scale
        lines.append({
            "text": text,
            "bbox": [int(round(x0)), int(round(y0)), int(round(x1 - x0)), int(round(y1 - y0))],
        })
    full = "\n".join(l["text"] for l in lines)
    return {"text": full, "chars": sum(1 for c in full if not c.isspace()), "lines": lines}


def _render_pdf_page(doc, page_no: int, dpi: int) -> tuple[bytes, int, int, dict]:
    page = doc.load_page(page_no - 1)
    pix = page.get_pixmap(dpi=dpi, alpha=False)
    return pix.tobytes("png"), pix.width, pix.height, _pdf_text_layer(page, dpi / 72.0)


def _tiff_frames(raw: bytes) -> list[Image.Image]:
    try:
        img = Image.open(io.BytesIO(raw))
        return [f.convert("RGB") for f in ImageSequence.Iterator(img)]
    except Exception as exc:
        raise HTTPException(status_code=400, detail="unreadable tiff") from exc


def _page_range(payload: dict, count: int) -> tuple[int, int]:
    first = int(payload.get("first_page") or 1)
    last = int(payload.get("last_page") or count)
    first = max(first, 1)
    if first > count:
        raise HTTPException(status_code=400, detail=f"first_page {first} > page_count {count}")
    last = min(max(last, first), count, first + MAX_PAGES_PER_CALL - 1)
    return first, last


@app.post("/rasterize")
def rasterize(payload: dict):
    try:
        raw = base64.b64decode(payload.get("file_b64") or "", validate=False)
    except Exception as exc:
        raise HTTPException(status_code=400, detail="bad file_b64") from exc
    if not raw:
        raise HTTPException(status_code=400, detail="empty file")
    dpi = _clamp_dpi(payload.get("dpi"))
    ctype = str(payload.get("content_type") or "")
    pages = []
    if ctype == "application/pdf" or _is_pdf(raw):
        doc = _open_pdf(raw)
        try:
            count = doc.page_count
            first, last = _page_range(payload, count)
            for n in range(first, last + 1):
                png, w, h, text = _render_pdf_page(doc, n, dpi)
                pages.append({"page": n, "png_b64": base64.b64encode(png).decode("ascii"),
                              "width": w, "height": h, "text_layer": text})
        finally:
            doc.close()
    else:
        # TIFF (multi-frame) or a single image: frames are already raster;
        # keep native resolution, just normalise to PNG.
        frames = _tiff_frames(raw) if (ctype == "image/tiff" or _is_tiff(raw)) else [_open_image(raw)]
        count = len(frames)
        if count == 0:
            raise HTTPException(status_code=400, detail="0-frame image")
        first, last = _page_range(payload, count)
        for n in range(first, last + 1):
            img = frames[n - 1]
            pages.append({"page": n, "png_b64": base64.b64encode(_png_bytes(img)).decode("ascii"),
                          "width": img.width, "height": img.height, "text_layer": None})
    return {"page_count": count, "dpi": dpi, "pages": pages}


# ---------------------------------------------------------------- recognition input


def _open_image(raw: bytes) -> Image.Image:
    try:
        return Image.open(io.BytesIO(raw)).convert("RGB")
    except Exception as exc:
        raise HTTPException(status_code=400, detail="unreadable image") from exc


def _page_image(raw: bytes, payload: dict) -> Image.Image:
    """Одна страница для распознавания. PDF/многостраничный TIFF требуют
    "page" (по умолчанию 1): отрисовывается только эта страница."""
    page = int(payload.get("page") or 1)
    if _is_pdf(raw):
        doc = _open_pdf(raw)
        try:
            if not 1 <= page <= doc.page_count:
                raise HTTPException(status_code=400, detail="page out of range")
            png, _w, _h, _t = _render_pdf_page(doc, page, _clamp_dpi(payload.get("dpi")))
        finally:
            doc.close()
        return Image.open(io.BytesIO(png)).convert("RGB")
    if _is_tiff(raw):
        frames = _tiff_frames(raw)
        if not 1 <= page <= len(frames):
            raise HTTPException(status_code=400, detail="page out of range")
        return frames[page - 1]
    return _open_image(raw)


def _load_image(payload: dict) -> Image.Image:
    for key in ("image_b64", "pdf_b64"):
        if key in payload:
            try:
                raw = base64.b64decode(payload[key])
            except Exception as exc:
                raise HTTPException(status_code=400, detail=f"bad {key}") from exc
            return _page_image(raw, payload)
    if "image_url" in payload:
        try:
            with urllib.request.urlopen(payload["image_url"], timeout=30) as resp:
                raw = resp.read()
        except Exception as exc:
            raise HTTPException(status_code=400, detail="cannot fetch image_url") from exc
        return _page_image(raw, payload)
    raise HTTPException(status_code=400, detail="нужен image_b64, pdf_b64 или image_url")


@app.get("/health")
def health():
    return {"status": "ok"}


@app.post("/predict")
def predict(payload: dict):
    img = _load_image(payload)
    lang = str(payload.get("lang") or payload.get("lang_hint") or "ru")
    try:
        engine, used = _get_engine(lang)
        with tempfile.NamedTemporaryFile(suffix=".png", delete=False) as tmp:
            img.save(tmp.name)
            result = engine.ocr(tmp.name, cls=True)
        Path(tmp.name).unlink(missing_ok=True)
    except Exception as exc:
        log.exception("paddle ocr failed")
        raise HTTPException(status_code=500, detail="ocr failed") from exc
    raw_lines = result[0] if result and result[0] else []
    texts, boxes, lines = [], [], []
    for box, (text, conf) in raw_lines:
        xs = [p[0] for p in box]
        ys = [p[1] for p in box]
        x1, y1, x2, y2 = int(min(xs)), int(min(ys)), int(max(xs)), int(max(ys))
        texts.append(text)
        boxes.append([x1, y1, x2, y2])
        lines.append({"text": text, "bbox": [x1, y1, x2 - x1, y2 - y1], "confidence": float(conf)})
    # A blank page is confidently empty (Go keeps Confidence for 0 lines).
    mean = sum(l["confidence"] for l in lines) / len(lines) if lines else 1.0
    return {"lines": lines, "confidence": mean, "text": "\n".join(texts), "boxes": boxes,
            "lang": used, "engine": "paddle"}


@app.post("/predict-tesseract")
def predict_tesseract(payload: dict, lang: str = "kaz"):
    img = _load_image(payload)
    allowed = {"kaz", "rus", "eng", "kaz+rus", "kaz+eng"}
    if lang not in allowed:
        raise HTTPException(status_code=400, detail=f"lang должен быть одним из {sorted(allowed)}")
    with tempfile.NamedTemporaryFile(suffix=".png", delete=False) as tmp:
        img.save(tmp.name)
        path = tmp.name
    try:
        out = subprocess.run(
            ["tesseract", path, "stdout", "-l", lang],
            capture_output=True, text=True, timeout=120, check=False,
        )
    finally:
        Path(path).unlink(missing_ok=True)
    if out.returncode != 0:
        log.error("tesseract failed rc=%s", out.returncode)
        raise HTTPException(status_code=500, detail="tesseract failed")
    return {"text": out.stdout, "boxes": [], "lang": lang, "engine": f"tesseract-{lang}"}
