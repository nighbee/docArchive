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

// Tesseract is the CPU fallback backend: POST {baseURL}/ocr.
// It runs when paddle 5xxes or returns mean confidence < 0.5.
// Same wire contract as devmock so CI fixtures double as its tests.
type Tesseract struct {
	baseURL string
	client  *http.Client
}

// NewTesseract builds the fallback backend (stub HTTP until the
// tesseract sidecar lands; contract matches devmock POST /ocr).
func NewTesseract(baseURL string, timeout time.Duration) *Tesseract {
	return &Tesseract{baseURL: baseURL, client: &http.Client{Timeout: timeout}}
}

// Name implements Recognizer.
func (t *Tesseract) Name() string { return "tesseract" }

// Recognize implements Recognizer.
func (t *Tesseract) Recognize(ctx context.Context, req domain.RecognizeRequest) (domain.PageResult, error) {
	payload, err := json.Marshal(map[string]any{
		"image": imageB64(req.ImageBytes),
		"lang":  langOr(req.LangHint),
		"dpi":   dpiOr(req.DPI),
	})
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("encode tesseract request", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/ocr", bytes.NewReader(payload))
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
	res, err := decodeDevMock(raw, resp.StatusCode)
	if err != nil {
		return domain.PageResult{}, err
	}
	res.Engine = "tesseract"
	return res, nil
}

func imageB64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func langOr(hint string) string {
	if hint != "" {
		return hint
	}
	return "rus"
}

func dpiOr(dpi int) int {
	if dpi > 0 {
		return dpi
	}
	return 300
}
