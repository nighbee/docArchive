"""Минимальный OCR HTTP-сервис: PaddleOCR (ru/en) + Tesseract-fallback (kaz).

Контракт (согласован с backend B3, заморожен до E2E):
  GET  /health -> {"status": "ok"}
  POST /predict {"image_b64": "<base64 png/jpg>"} или {"image_url": "http://..."}
       -> {"text": str, "boxes": [[x1,y1,x2,y2]...], "lang": str, "engine": "paddle"}
  POST /predict-tesseract?lang=kaz  (тот же вход)
       -> {"text": str, "boxes": [], "lang": "kaz", "engine": "tesseract-kaz"}

SLO: < 2 c/стр на 8 vCPU (план S11). Текст документа в логи НЕ пишется.
"""
from __future__ import annotations

import base64
import io
import logging
import subprocess
import tempfile
import urllib.request
from pathlib import Path

from fastapi import FastAPI, HTTPException
from PIL import Image

log = logging.getLogger("ocr")
logging.basicConfig(level=logging.INFO, format='{"level":"%(levelname)s","msg":"%(message)s"}')

app = FastAPI(title="docarchive-ocr")

_ocr_ru = None
_ocr_en = None


def _get_engine(lang: str):
    global _ocr_ru, _ocr_en
    try:
        from paddleocr import PaddleOCR
    except ImportError as exc:  # pragma: no cover
        raise RuntimeError("PaddleOCR не установлен в образе") from exc
    if lang.startswith("en") :
        if _ocr_en is None:
            _ocr_en = PaddleOCR(lang="en", show_log=False)
        return _ocr_en, "en"
    if _ocr_ru is None:
        _ocr_ru = PaddleOCR(lang="ru", show_log=False)
    return _ocr_ru, "ru"


def _load_image(payload: dict) -> Image.Image:
    if "image_b64" in payload:
        try:
            raw = base64.b64decode(payload["image_b64"])
        except Exception as exc:
            raise HTTPException(status_code=400, detail="bad image_b64") from exc
        return Image.open(io.BytesIO(raw)).convert("RGB")
    if "image_url" in payload:
        try:
            with urllib.request.urlopen(payload["image_url"], timeout=30) as resp:
                raw = resp.read()
        except Exception as exc:
            raise HTTPException(status_code=400, detail="cannot fetch image_url") from exc
        return Image.open(io.BytesIO(raw)).convert("RGB")
    raise HTTPException(status_code=400, detail="нужен image_b64 или image_url")


@app.get("/health")
def health():
    return {"status": "ok"}


@app.post("/predict")
def predict(payload: dict):
    img = _load_image(payload)
    lang = str(payload.get("lang", "ru"))
    try:
        engine, used = _get_engine(lang)
        with tempfile.NamedTemporaryFile(suffix=".png", delete=False) as tmp:
            img.save(tmp.name)
            result = engine.ocr(tmp.name, cls=True)
        Path(tmp.name).unlink(missing_ok=True)
    except Exception as exc:
        log.exception("paddle ocr failed")
        raise HTTPException(status_code=500, detail="ocr failed") from exc
    lines = result[0] if result and result[0] else []
    texts, boxes = [], []
    for box, (text, _conf) in lines:
        texts.append(text)
        xs = [p[0] for p in box]
        ys = [p[1] for p in box]
        boxes.append([min(xs), min(ys), max(xs), max(ys)])
    return {"text": "\n".join(texts), "boxes": boxes, "lang": used, "engine": "paddle"}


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
