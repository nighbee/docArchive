"""Contract tests for the OCR service rasterisation and page input.

Run (needs fastapi, httpx, pillow, pymupdf; PaddleOCR/Tesseract are NOT
needed — the Paddle engine is replaced by a fake):

    python -m pytest deploy/compose/ocr/tests -q
"""
from __future__ import annotations

import base64
import io
import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

fitz = pytest.importorskip("pymupdf")
pytest.importorskip("httpx")
from fastapi.testclient import TestClient  # noqa: E402
from PIL import Image  # noqa: E402

import server  # noqa: E402

client = TestClient(server.app)

PAGE_TEXTS = [
    "Page one: Contract No. 1245/21 between Example LLP and the Railway company, dated 12.04.2021.",
    "Page two: The applicant requests recognition of force majeure circumstances for delivery.",
    "",  # page three: a "scan" (drawing only, no text layer)
]


def _three_page_pdf() -> bytes:
    doc = fitz.open()
    for i, text in enumerate(PAGE_TEXTS):
        page = doc.new_page(width=595, height=842)
        if text:
            page.insert_textbox(fitz.Rect(50, 50, 545, 400), text, fontsize=14)
        else:
            page.draw_rect(fitz.Rect(100 + 20 * i, 100, 400, 300), color=(0, 0, 0), fill=(0.2, 0.2, 0.2))
    out = doc.tobytes()
    doc.close()
    return out


def _b64(b: bytes) -> str:
    return base64.b64encode(b).decode("ascii")


def _rasterize(raw: bytes, ctype: str, **kw):
    body = {"file_b64": _b64(raw), "content_type": ctype, **kw}
    return client.post("/rasterize", json=body)


def test_pdf_rasterises_to_distinct_real_pngs_with_text_layer():
    resp = _rasterize(_three_page_pdf(), "application/pdf", dpi=100, first_page=1, last_page=10)
    assert resp.status_code == 200, resp.text
    out = resp.json()
    assert out["page_count"] == 3
    assert out["dpi"] == 100
    pages = out["pages"]
    assert [p["page"] for p in pages] == [1, 2, 3]
    pngs = [base64.b64decode(p["png_b64"]) for p in pages]
    assert len(set(pngs)) == 3, "every page must be its own render"
    for p, png in zip(pages, pngs):
        img = Image.open(io.BytesIO(png))
        assert img.format == "PNG"
        # A4 at 100 DPI ~ 827x1169 px.
        assert abs(img.width - 827) <= 2 and abs(img.height - 1169) <= 2
        assert (p["width"], p["height"]) == img.size

    t1, t2, t3 = (p["text_layer"] for p in pages)
    assert "1245/21" in t1["text"] and "force majeure" in t2["text"]
    assert t1["text"] != t2["text"]
    assert t1["chars"] >= 40 and t2["chars"] >= 40
    assert t3["chars"] == 0 and t3["lines"] == []
    # Line boxes are in PNG pixel space (inside the page, scaled from points).
    for line in t1["lines"]:
        x, y, w, h = line["bbox"]
        assert 0 <= x < 827 and 0 <= y < 1169 and w > 0 and h > 0


def test_rasterize_page_range_and_default_dpi():
    resp = _rasterize(_three_page_pdf(), "application/pdf", first_page=2, last_page=2, dpi=0)
    assert resp.status_code == 200
    out = resp.json()
    assert out["page_count"] == 3 and out["dpi"] == server.DEFAULT_DPI
    assert [p["page"] for p in out["pages"]] == [2]


def test_rasterize_multipage_tiff():
    frames = [Image.new("RGB", (64, 48), c) for c in ("white", "gray", "black")]
    buf = io.BytesIO()
    frames[0].save(buf, format="TIFF", save_all=True, append_images=frames[1:])
    resp = _rasterize(buf.getvalue(), "image/tiff")
    assert resp.status_code == 200, resp.text
    out = resp.json()
    assert out["page_count"] == 3
    pngs = [base64.b64decode(p["png_b64"]) for p in out["pages"]]
    assert len(set(pngs)) == 3
    assert all(p["text_layer"] is None for p in out["pages"])


@pytest.mark.parametrize("raw", [b"%PDF-1.4 garbage", b"not a pdf at all"])
def test_rasterize_corrupt_is_400(raw):
    resp = _rasterize(raw, "application/pdf")
    assert resp.status_code == 400


def test_rasterize_out_of_range_is_400():
    resp = _rasterize(_three_page_pdf(), "application/pdf", first_page=9, last_page=9)
    assert resp.status_code == 400


class _FakePaddle:
    """Records the image it was given; returns its size as text."""

    def __init__(self):
        self.seen = []

    def ocr(self, path, cls=True):
        img = Image.open(path)
        self.seen.append(img.tobytes())
        return [[[[[0, 0], [10, 0], [10, 5], [0, 5]], (f"{img.width}x{img.height}", 0.9)]]]


def test_predict_pdf_plus_page_renders_only_that_page(monkeypatch):
    fake = _FakePaddle()
    monkeypatch.setattr(server, "_get_engine", lambda lang: (fake, "rus"))
    pdf = _b64(_three_page_pdf())
    for n in (1, 2, 3):
        resp = client.post("/predict", json={"pdf_b64": pdf, "page": n, "dpi": 72})
        assert resp.status_code == 200, resp.text
        body = resp.json()
        assert body["engine"] == "paddle" and body["lang"] == "rus"
        assert body["lines"][0]["bbox"] == [0, 0, 10, 5]
        assert body["confidence"] == pytest.approx(0.9)
    assert len(fake.seen) == 3 and len(set(fake.seen)) == 3, "each page must reach the engine as its own image"


def test_predict_plain_png_unchanged(monkeypatch):
    fake = _FakePaddle()
    monkeypatch.setattr(server, "_get_engine", lambda lang: (fake, "rus"))
    buf = io.BytesIO()
    Image.new("RGB", (30, 20), "white").save(buf, format="PNG")
    resp = client.post("/predict", json={"image_b64": _b64(buf.getvalue())})
    assert resp.status_code == 200
    body = resp.json()
    assert body["text"] == "30x20" and body["boxes"] == [[0, 0, 10, 5]]
