# OCR engine image: PaddleOCR HTTP service (ru + en baked) with Tesseract `kaz`
# fallback available in the same image. Served on :8866, backed by /models volume.
#
# Layout:
#   GET  /health   -> "ok" (compose + K8s probes)
#   POST /rasterize -> PDF/TIFF original -> per-page PNGs (+ PDF text layer), PyMuPDF
#   POST /predict  -> { image_b64 | image_url | pdf_b64+page } -> { lines, confidence, text, boxes, lang }
#   POST /predict-tesseract?lang=kaz -> Tesseract fallback path
#   Full contract: docstring of server.py. Render DPI default: OCR_RASTER_DPI=300.
#
# GPU for OCR is explicitly NOT in MVP (CPU PaddleOCR per infra plan S11).
# If backend needs `ocrmypdf`/OpenCV preprocessing binaries that distroless
# cannot provide, this image (Debian slim) is where they live — worker images stay distroless.
#
# Build: docker build -f deploy/compose/ocr/Dockerfile -t docarchive-ocr-paddle:dev deploy/compose/ocr
# Models are downloaded at BUILD time so the offline bundle stays air-gapped.

FROM python:3.11-slim-bookworm AS base
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 PIP_NO_CACHE_DIR=1 OCR_RASTER_DPI=300
WORKDIR /srv/ocr

# System deps: OpenCV runtime libs + Tesseract with rus/eng/kaz data.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libgl1 libglib2.0-0 libsm6 libxext6 libxrender1 \
      tesseract-ocr tesseract-ocr-rus tesseract-ocr-eng tesseract-ocr-kaz \
      curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*

# Pinned engine deps (digest-pinned base recommended before release; see SBOM step).
RUN pip install --no-cache-dir \
      "paddleocr==2.7.3" \
      "paddlepaddle==3.0.0" \
      "fastapi==0.115.4" \
      "uvicorn[standard]==0.32.1" \
      "pillow==11.0.0" \
      "pymupdf==1.28.2" \
      "opencv-python-headless==4.10.0.84"

# Bake PaddleOCR detection+recognition models for ru/en at build time.
# (Warm-up download; real model dir is /root/.paddleocr — copy to /models for the volume.)
RUN python -c "from paddleocr import PaddleOCR; PaddleOCR(lang='ru'); PaddleOCR(lang='en')" \
 && mkdir -p /models && cp -r /root/.paddleocr/* /models/ 2>/dev/null || true

COPY server.py ./server.py

# Non-root service user (root group not needed; models volume mounted :ro at runtime).
RUN useradd -r -u 10001 ocr && chown -R ocr:ocr /srv/ocr /models
USER 10001

EXPOSE 8866
HEALTHCHECK --interval=15s --timeout=5s --start-period=60s --retries=5 \
  CMD curl -fsS http://127.0.0.1:8866/health | grep -q ok
ENTRYPOINT ["uvicorn", "server:app", "--host", "0.0.0.0", "--port", "8866", "--workers", "1"]
