package app

import (
	"testing"
	"time"
)

func TestSelectOCRPrimary(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{name: "devmock port", baseURL: "http://localhost:8090", want: "devmock"},
		{name: "devmock host marker", baseURL: "http://devmock:8090", want: "devmock"},
		{name: "paddle compose service", baseURL: "http://ocr:8866", want: "paddle"},
		{name: "paddle localhost", baseURL: "http://localhost:8866", want: "paddle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectOCRPrimary(tt.baseURL, time.Minute)
			if got.Name() != tt.want {
				t.Fatalf("selectOCRPrimary(%q).Name() = %q, want %q", tt.baseURL, got.Name(), tt.want)
			}
		})
	}
}
