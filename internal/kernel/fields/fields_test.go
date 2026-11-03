package fields

import "testing"

func TestValidateFieldValue(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		value   any
		wantErr bool
	}{
		{name: "bin ok", field: "applicant.bin", value: "123456789012"},
		{name: "bin short", field: "bin", value: "123", wantErr: true},
		{name: "bin alpha", field: "counterparty_bin", value: "12345678901a", wantErr: true},
		{name: "date ok", field: "contract_date", value: "2021-03-14"},
		{name: "date bad", field: "filed_at", value: "14.03.2021", wantErr: true},
		{name: "outcome ok", field: "outcome", value: "recognized"},
		{name: "outcome bad", field: "outcome", value: "признан", wantErr: true},
		{name: "free text ok", field: "contract_subject", value: "anything"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateFieldValue(tt.field, tt.value)
			if tt.wantErr && err == nil {
				t.Fatal("want error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
