// Package infrastructure holds the OCR engine adapters (devmock, paddle,
// tesseract) behind the application Recognizer port.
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

var _ application.Recognizer = (*Paddle)(nil)

// paddleRequest is the POST {baseURL}/predict wire shape.
type paddleRequest struct {
	ImageB64 string        `json:"image_b64"`
	LangHint string        `json:"lang_hint"`
	DPI      int           `json:"dpi"`
	Options  paddleOptions `json:"options"`
}

type paddleOptions struct {
	Deskew  bool `json:"deskew"`
	Denoise bool `json:"denoise"`
}

// paddleLine is one normalized OCR line.
type paddleLine struct {
	Text       string  `json:"text"`
	BBox       [4]int  `json:"bbox"`
	Box        [4]int  `json:"box"`
	Confidence float64 `json:"confidence"`
}

// paddleResponse mirrors POST {baseURL}/predict and the tesseract
// /predict-tesseract route: lines with bboxes, or flat {text, boxes} plus
// {confidence, lang, engine}. Both are accepted; lines win when present.
// deploy/compose/ocr/server.py /predict returns both (lines carry the
// per-line Paddle confidence, so the <0.5 fallback rule sees real numbers);
// /predict-tesseract returns the flat shape only. The request image_b64 is
// always ONE page (pages/{doc}/{n}.png); see rasterizer.go for PDF/TIFF.
type paddleResponse struct {
	Lines      []paddleLine `json:"lines"`
	Text       string       `json:"text"`
	Boxes      [][]int      `json:"boxes"`
	Confidence float64      `json:"confidence"`
	Lang       string       `json:"lang"`
	Engine     string       `json:"engine"`
}

// Paddle is the primary OCR backend: POST {baseURL}/predict.
// Low mean confidence (<0.5) never errors here; the application layer
// falls back to Tesseract once and records the engine label.
type Paddle struct {
	baseURL string
	timeout time.Duration
	client  *http.Client
}

// NewPaddle builds the primary backend (default http://ocr:8866).
func NewPaddle(baseURL string, timeout time.Duration) *Paddle {
	return &Paddle{baseURL: baseURL, timeout: timeout, client: &http.Client{Timeout: timeout}}
}

// Name implements Recognizer.
func (p *Paddle) Name() string { return "paddle" }

// Recognize implements Recognizer.
func (p *Paddle) Recognize(ctx context.Context, req domain.RecognizeRequest) (domain.PageResult, error) {
	payload, err := json.Marshal(paddleRequest{
		ImageB64: base64.StdEncoding.EncodeToString(req.ImageBytes),
		LangHint: paddleLang(req.LangHint),
		DPI:      paddleDPI(req.DPI),
		Options:  paddleOptions{Deskew: true, Denoise: true},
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
	lines := normalizePaddleLines(out)
	res := domain.PageResult{Lines: lines, Confidence: out.Confidence, Lang: out.Lang, Engine: "paddle"}
	if res.Lang == "" {
		res.Lang = domain.DetectLang(joinPaddleLines(lines))
	}
	return res, nil
}

// normalizePaddleLines maps lines {text,bbox:[x,y,w,h],confidence} to
// domain lines. The legacy "box" key is accepted as an alias. When the
// engine returns flat {text, boxes} (compose service), each text line
// pairs with the same-index box ([x1,y1,x2,y2] -> [x,y,w,h]).
func normalizePaddleLines(out paddleResponse) []domain.Line {
	if len(out.Lines) > 0 {
		lines := make([]domain.Line, 0, len(out.Lines))
		for _, l := range out.Lines {
			bbox := l.BBox
			if bbox == [4]int{} {
				bbox = l.Box
			}
			lines = append(lines, domain.Line{BBox: bbox, Text: l.Text, Confidence: l.Confidence})
		}
		return lines
	}
	if out.Text == "" {
		return nil
	}
	texts := splitPaddleText(out.Text)
	lines := make([]domain.Line, 0, len(texts))
	for i, t := range texts {
		var bbox [4]int
		if i < len(out.Boxes) && len(out.Boxes[i]) == 4 {
			x1, y1, x2, y2 := out.Boxes[i][0], out.Boxes[i][1], out.Boxes[i][2], out.Boxes[i][3]
			bbox = [4]int{x1, y1, x2 - x1, y2 - y1}
		}
		lines = append(lines, domain.Line{BBox: bbox, Text: t})
	}
	return lines
}

func splitPaddleText(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

func joinPaddleLines(lines []domain.Line) string {
	var sb bytes.Buffer
	for i, l := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(l.Text)
	}
	return sb.String()
}

func paddleLang(hint string) string {
	if hint != "" {
		return hint
	}
	return "rus"
}

func paddleDPI(dpi int) int {
	if dpi > 0 {
		return dpi
	}
	return 300
}
