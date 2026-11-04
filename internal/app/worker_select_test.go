package app

import (
	"testing"
	"time"
)

func TestSelectOCRPrimary(t *testing.T) {
	tests := []struct {
		name    string
		backend string
		baseURL string
		want    string
	}{
		{name: "devmock explicit", backend: "devmock", baseURL: "http://localhost:8090", want: "devmock"},
		{name: "devmock case-insensitive", backend: "DevMock", baseURL: "http://ocr:8866", want: "devmock"},
		{name: "paddle default", backend: "paddle", baseURL: "http://ocr:8866", want: "paddle"},
		{name: "paddle localhost", backend: "paddle", baseURL: "http://localhost:8866", want: "paddle"},
		// The URL no longer decides: 8090 with paddle backend is paddle
		// (e.g. a real service on the dev port), and the OCR host with
		// devmock backend is devmock (CI override).
		{name: "url does not sniff 8090", backend: "paddle", baseURL: "http://localhost:8090", want: "paddle"},
		{name: "url does not sniff hostname", backend: "devmock", baseURL: "http://ocr:8866", want: "devmock"},
		{name: "empty backend is paddle", backend: "", baseURL: "http://ocr:8866", want: "paddle"},
		{name: "unknown backend is paddle", backend: "vllm", baseURL: "http://ocr:8866", want: "paddle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectOCRPrimary(tt.backend, tt.baseURL, time.Minute)
			if got.Name() != tt.want {
				t.Fatalf("selectOCRPrimary(%q, %q).Name() = %q, want %q", tt.backend, tt.baseURL, got.Name(), tt.want)
			}
		})
	}
}
