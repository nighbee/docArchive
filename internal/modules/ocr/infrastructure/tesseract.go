package infrastructure

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"docarchive/internal/modules/ocr/application"
	"docarchive/internal/modules/ocr/domain"
)

var _ application.Recognizer = (*Tesseract)(nil)

// Tesseract is the CPU/Kazakh fallback backend: POST {baseURL}/predict-tesseract?lang={kaz|rus|eng}.
// It runs when paddle 5xxes or returns mean confidence < 0.5.
// Wire contract matches deploy/compose/ocr/server.py (frozen):
//
//	POST /predict-tesseract?lang=kaz  {"image_b64": "<base64 png/jpg of ONE page>"}
//	-> {"text": str, "boxes": [[x1,y1,x2,y2]...], "lang": str, "engine": "tesseract-{lang}"}
type Tesseract struct {
	baseURL string
	client  *http.Client
}

// NewTesseract builds the fallback backend (default http://ocr:8866,
// same service as paddle on a different route).
func NewTesseract(baseURL string, timeout time.Duration) *Tesseract {
	return &Tesseract{baseURL: baseURL, client: &http.Client{Timeout: timeout}}
}

// Name implements Recognizer.
func (t *Tesseract) Name() string { return "tesseract" }

// Recognize implements Recognizer.
func (t *Tesseract) Recognize(ctx context.Context, req domain.RecognizeRequest) (domain.PageResult, error) {
	payload, err := json.Marshal(map[string]any{
		"image_b64": imageB64(req.ImageBytes),
	})
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("encode tesseract request", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		t.baseURL+"/predict-tesseract?lang="+tesseractLang(req.LangHint), bytes.NewReader(payload))
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("build tesseract POST", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(httpReq)
	if err != nil {
		return domain.PageResult{}, domain.NewRetriable("tesseract unreachable", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return domain.PageResult{}, domain.NewRetriable("read tesseract body", err)
	}
	if resp.StatusCode >= 500 || resp.StatusCode == 429 {
		return domain.PageResult{}, domain.NewRetriable(fmt.Sprintf("tesseract status %d", resp.StatusCode), nil)
	}
	if resp.StatusCode != http.StatusOK {
		return domain.PageResult{}, domain.NewFatal(fmt.Sprintf("tesseract status %d", resp.StatusCode), nil)
	}
	var out paddleResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return domain.PageResult{}, domain.NewRetriable("decode tesseract response", err)
	}
	lines := normalizePaddleLines(out)
	res := domain.PageResult{Lines: lines, Confidence: out.Confidence, Lang: out.Lang, Engine: out.Engine}
	if res.Engine == "" {
		res.Engine = "tesseract"
	}
	if res.Lang == "" {
		res.Lang = domain.DetectLang(joinPaddleLines(lines))
	}
	return res, nil
}

func imageB64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// tesseractLang maps our lang hints onto the server's allowed set
// (kaz, rus, eng, kaz+rus, kaz+eng). The endpoint is the Kazakh/CPU
// fallback, so anything unrecognized defaults to kaz.
func tesseractLang(hint string) string {
	switch hint {
	case "rus", "ru":
		return "rus"
	case "eng", "en":
		return "eng"
	default:
		return "kaz"
	}
}
