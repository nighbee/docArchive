package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"

	"docarchive/internal/modules/ocr/application"
	"docarchive/internal/modules/ocr/domain"
)

var (
	_ application.Recognizer = (*DevMock)(nil)
	_ application.Recognizer = (*Paddle)(nil)
)

// devMockRequest is the body devmock ignores (it returns canned lines),
// kept versioned so a real engine can replace it without client churn.
type devMockLine struct {
	Text       string  `json:"text"`
	BBox       [4]int  `json:"bbox"`
	Confidence float64 `json:"confidence"`
}

type devMockResponse struct {
	Lang       string       `json:"lang"`
	Confidence float64      `json:"confidence"`
	Lines      []devMockLine `json:"lines"`
}

// DevMock is the CI/local OCR backend: POST {OCR_BASE_URL}/ocr.
// It exists so the pipeline is end-to-end testable without a GPU.
type DevMock struct {
	baseURL string
	client  *http.Client
}

// NewDevMock builds the CI backend against the devmock POST /ocr shape.
func NewDevMock(baseURL string, timeout time.Duration) *DevMock {
	return &DevMock{baseURL: baseURL, client: &http.Client{Timeout: timeout}}
}

// Name implements Recognizer.
func (d *DevMock) Name() string { return "devmock" }

// Recognize implements Recognizer.
func (d *DevMock) Recognize(ctx context.Context, req domain.RecognizeRequest) (domain.PageResult, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	hint := req.LangHint
	if hint == "" {
		hint = "rus"
	}
	_ = w.WriteField("lang", hint)
	_ = w.WriteField("dpi", fmt.Sprint(dpiOr(req.DPI)))
	fw, err := w.CreateFormFile("image", "page.png")
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("build ocr request", err)
	}
	if _, err := fw.Write(req.ImageBytes); err != nil {
		return domain.PageResult{}, domain.NewFatal("write ocr image", err)
	}
	if err := w.Close(); err != nil {
		return domain.PageResult{}, domain.NewFatal("close ocr request", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+"/ocr", &body)
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("build ocr POST", err)
	}
	httpReq.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := d.client.Do(httpReq)
	if err != nil {
		return domain.PageResult{}, domain.NewRetriable("ocr unreachable", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return domain.PageResult{}, domain.NewRetriable("read ocr body", err)
	}
	return decodeDevMock(raw, resp.StatusCode)
}

func decodeDevMock(raw []byte, status int) (domain.PageResult, error) {
	if status >= 500 || status == 429 {
		return domain.PageResult{}, domain.NewRetriable(fmt.Sprintf("ocr status %d", status), nil)
	}
	if status != http.StatusOK {
		return domain.PageResult{}, domain.NewFatal(fmt.Sprintf("ocr status %d", status), nil)
	}
	var out devMockResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return domain.PageResult{}, domain.NewRetriable("decode ocr response", err)
	}
	lines := make([]domain.Line, 0, len(out.Lines))
	for _, l := range out.Lines {
		lines = append(lines, domain.Line{BBox: l.BBox, Text: l.Text, Confidence: l.Confidence})
	}
	res := domain.PageResult{Lines: lines, Confidence: out.Confidence, Lang: out.Lang, Engine: "devmock"}
	if res.Lang == "" {
		res.Lang = "rus"
	}
	return res, nil
}

// paddleResponse mirrors POST http://ocr:8866/predict: lines with bboxes.
type paddleLine struct {
	Text       string   `json:"text"`
	Box        [4]int   `json:"box"`
	Confidence float64  `json:"confidence"`
	BoxAlt    []int    `json:"bbox"`
}

type paddleResponse struct {
	Lines      []paddleLine `json:"lines"`
	Confidence float64      `json:"confidence"`
	Lang       string       `json:"lang"`
}

// Paddle is the primary GPU OCR backend: POST {baseURL}/predict.
// Low mean confidence (<0.5) never errors here; the application layer
// falls back to Tesseract once and records the engine label.
type Paddle struct {
	baseURL string
	client  *http.Client
}

// NewPaddle builds the primary backend (default http://ocr:8866).
func NewPaddle(baseURL string, timeout time.Duration) *Paddle {
	return &Paddle{baseURL: baseURL, client: &http.Client{Timeout: timeout}}
}

// Name implements Recognizer.
func (p *Paddle) Name() string { return "paddle" }

// Recognize implements Recognizer.
func (p *Paddle) Recognize(ctx context.Context, req domain.RecognizeRequest) (domain.PageResult, error) {
	payload, err := json.Marshal(map[string]any{
		"image": imageB64(req.ImageBytes),
		"lang":  langOr(req.LangHint),
		"dpi":   dpiOr(req.DPI),
	})
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("encode paddle request", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/predict", bytes.NewReader(payload))
	if err != nil {
		return domain.PageResult{}, domain.NewFatal("build paddle POST", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return domain.PageResult{}, domain.NewRetriable("paddle unreachable", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return domain.PageResult{}, domain.NewRetriable("read paddle body", err)
	}
	if resp.StatusCode >= 500 || resp.StatusCode == 429 {
		return domain.PageResult{}, domain.NewRetriable(fmt.Sprintf("paddle status %d", resp.StatusCode), nil)
	}
	if resp.StatusCode != http.StatusOK {
		return domain.PageResult{}, domain.NewFatal(fmt.Sprintf("paddle status %d", resp.StatusCode), nil)
	}
	var out paddleResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return domain.PageResult{}, domain.NewRetriable("decode paddle response", err)
	}
	lines := make([]domain.Line, 0, len(out.Lines))
	for _, l := range out.Lines {
		bbox := l.Box
		if bbox == [4]int{} && len(l.BoxAlt) == 4 {
			copy(bbox[:], l.BoxAlt)
		}
		lines = append(lines, domain.Line{BBox: bbox, Text: l.Text, Confidence: l.Confidence})
	}
	res := domain.PageResult{Lines: lines, Confidence: out.Confidence, Lang: out.Lang, Engine: "paddle"}
	if res.Lang == "" {
		res.Lang = domain.DetectLang(joinLines(lines))
	}
	return res, nil
}

func joinLines(lines []domain.Line) string {
	var sb bytes.Buffer
	for i, l := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(l.Text)
	}
	return sb.String()
}
