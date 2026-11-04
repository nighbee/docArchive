package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"docarchive/internal/kernel"
)

func errorCode(err error) string { return string(kernel.CodeOf(err)) }

func TestNormalizeStatus(t *testing.T) {
	tests := []struct {
		name  string
		in    string
		want  Status
		dbOut string
	}{
		{name: "open passthrough", in: "open", want: StatusOpen, dbOut: "open"},
		{name: "claimed passthrough", in: "claimed", want: StatusClaimed, dbOut: "claimed"},
		{name: "done passthrough", in: "done", want: StatusDone, dbOut: "done"},
		// 00001_init.sql used `approved`; 00003 renamed it to `done`.
		// Reads map the legacy value defensively; writes always use `done`.
		{name: "legacy approved reads as done", in: "approved", want: StatusDone, dbOut: "done"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeStatus(tt.in); got != tt.want {
				t.Fatalf("NormalizeStatus(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if got := Status(tt.in).DBValue(); got != tt.dbOut {
				t.Fatalf("DBValue(%q) = %q, want %q", tt.in, got, tt.dbOut)
			}
		})
	}
}

func TestTaskClaim(t *testing.T) {
	owner := uuid.New()
	other := uuid.New()
	now := time.Now()

	tests := []struct {
		name    string
		task    Task
		user    uuid.UUID
		at      time.Time
		wantErr string // kernel problem code, "" = success
		check   func(t *testing.T, task Task)
	}{
		{name: "happy path: open claimed", task: Task{Status: StatusOpen}, user: owner, at: now,
			check: func(t *testing.T, task Task) {
				t.Helper()
				if task.Status != StatusClaimed {
					t.Fatalf("status = %q, want claimed", task.Status)
				}
				if task.AssigneeID == nil || *task.AssigneeID != owner {
					t.Fatalf("assignee not set to claimer")
				}
				if task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(now) {
					t.Fatalf("lease not extended")
				}
				if task.LeaseExpiresAt.Sub(now) != LeaseDuration {
					t.Fatalf("lease = %v, want %v", task.LeaseExpiresAt.Sub(now), LeaseDuration)
				}
			}},
		{name: "re-claim by owner extends lease", task: Task{Status: StatusClaimed, AssigneeID: &owner},
			user: owner, at: now.Add(time.Hour),
			check: func(t *testing.T, task Task) {
				t.Helper()
				if task.Status != StatusClaimed {
					t.Fatalf("status = %q, want claimed", task.Status)
				}
				if !task.LeaseExpiresAt.Equal(now.Add(time.Hour).Add(LeaseDuration)) {
					t.Fatalf("lease not extended to now+30m: %v", task.LeaseExpiresAt)
				}
			}},
		{name: "second claimer gets task_already_claimed", task: Task{Status: StatusClaimed, AssigneeID: &owner},
			user: other, at: now, wantErr: "task_already_claimed"},
		{name: "done cannot be claimed", task: Task{Status: StatusDone}, user: other, at: now, wantErr: "invalid_state"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.task.Claim(tt.user, tt.at)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Claim() error = %v", err)
				}
				tt.check(t, tt.task)
				return
			}
			if err == nil {
				t.Fatalf("Claim() = nil, want %q", tt.wantErr)
			}
			if got := errorCode(err); got != tt.wantErr {
				t.Fatalf("Claim() code = %q, want %q (%v)", got, tt.wantErr, err)
			}
		})
	}
}

func TestTaskLeaseExpiry(t *testing.T) {
	now := time.Now()
	owner := uuid.New()
	expired := now.Add(-time.Minute)
	future := now.Add(time.Hour)
	claimedAt := now.Add(-time.Hour)

	tests := []struct {
		name string
		task Task
		want bool
	}{
		{name: "open never expires", task: Task{Status: StatusOpen}, want: false},
		{name: "done never expires", task: Task{Status: StatusDone}, want: false},
		{name: "claimed with future lease", task: Task{Status: StatusClaimed, AssigneeID: &owner, LeaseExpiresAt: &future}, want: false},
		{name: "claimed with past lease", task: Task{Status: StatusClaimed, AssigneeID: &owner, LeaseExpiresAt: &expired}, want: true},
		{name: "claimed with old claimed_at and no lease column", task: Task{Status: StatusClaimed, AssigneeID: &owner, ClaimedAt: &claimedAt}, want: true},
		{name: "claimed with no timestamps is expired", task: Task{Status: StatusClaimed, AssigneeID: &owner}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.task.IsLeaseExpired(now); got != tt.want {
				t.Fatalf("IsLeaseExpired() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateFieldValue(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		value   any
		wantErr bool
	}{
		{name: "valid BIN", field: "applicant_bin", value: "123456789012", wantErr: false},
		{name: "short BIN", field: "applicant_bin", value: "123", wantErr: true},
		{name: "non-digit BIN", field: "counterparty_bin", value: "12345678901x", wantErr: true},
		{name: "valid date", field: "contract_date", value: "2024-02-15", wantErr: false},
		{name: "bad date", field: "contract_date", value: "15.02.2024", wantErr: true},
		{name: "valid outcome", field: "outcome", value: "recognized", wantErr: false},
		{name: "bad outcome", field: "outcome", value: "maybe", wantErr: true},
		{name: "passthrough field", field: "contract_subject", value: "anything", wantErr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateFieldValue(tt.field, tt.value); (err != nil) != tt.wantErr {
				t.Fatalf("ValidateFieldValue(%q, %v) err = %v, wantErr %v", tt.field, tt.value, err, tt.wantErr)
			}
		})
	}
}

func TestMissingRequired(t *testing.T) {
	snap := ExtractionSnapshot{
		Fields: map[string]FieldValue{
			"applicant":      {Value: "ACME", Status: "corrected"},
			"counterparty":   {Value: nil, Status: "missing"},
			"contract_date":  {Value: "2024-01-01", Status: "extracted"},
			"outcome":        {Value: "", Status: "extracted"},
			"extra_unneeded": {Value: "x", Status: "extracted"},
		},
		RequiredFields: []string{"applicant", "counterparty", "contract_date", "outcome"},
	}
	if got := snap.MissingRequired(nil); len(got) != 2 {
		t.Fatalf("MissingRequired(nil) = %v, want 2 entries", got)
	}
	if got := snap.MissingRequired([]string{"counterparty", "outcome"}); len(got) != 0 {
		t.Fatalf("MissingRequired(missing_ok) = %v, want empty", got)
	}
}

func TestListCursorRoundTrip(t *testing.T) {
	conf := 0.42
	id := uuid.New()
	enc := EncodeListCursor(&conf, id)
	gotConf, gotID, err := DecodeListCursor(enc)
	if err != nil {
		t.Fatalf("DecodeListCursor error = %v", err)
	}
	if gotConf != conf || gotID != id {
		t.Fatalf("round trip = (%v, %v), want (%v, %v)", gotConf, gotID, conf, id)
	}
	if _, _, err := DecodeListCursor("!!!not-base64!!!"); err == nil {
		t.Fatalf("DecodeListCursor(bad) = nil, want error")
	}
	// NULL confidence sorts last: encoded above the 0..1 range.
	encNil := EncodeListCursor(nil, id)
	gotConf, _, err = DecodeListCursor(encNil)
	if err != nil || gotConf != 2.0 {
		t.Fatalf("nil confidence cursor = (%v, %v), want (2.0, nil)", gotConf, err)
	}
}

// --- TDD edge cases: claim/release/approve state machine (TC-REV-01..06) ---

func TestTaskReleaseEdges(t *testing.T) {
	owner := uuid.New()
	now := time.Now()
	// Release an open task: stays open (idempotent; service layer rejects
	// stranger releases with 409, domain Release is unconditional reset).
	open := Task{Status: StatusOpen}
	open.Release(now)
	if open.Status != StatusOpen || open.AssigneeID != nil {
		t.Fatalf("release open must stay open: %+v", open)
	}
	// Release clears assignment + lease timestamps.
	exp := now.Add(time.Minute)
	claimed := Task{Status: StatusClaimed, AssigneeID: &owner, LeaseExpiresAt: &exp, ClaimedAt: &now}
	claimed.Release(now.Add(time.Second))
	if claimed.Status != StatusOpen || claimed.AssigneeID != nil || claimed.LeaseExpiresAt != nil || claimed.ClaimedAt != nil {
		t.Fatalf("release must reset to open/unassigned/no-lease: %+v", claimed)
	}
	if !claimed.UpdatedAt.Equal(now.Add(time.Second)) {
		t.Fatalf("release must bump UpdatedAt: %+v", claimed)
	}
	// A claimed task with an expired lease still releases cleanly.
	past := now.Add(-time.Hour)
	stale := Task{Status: StatusClaimed, AssigneeID: &owner, LeaseExpiresAt: &past}
	stale.Release(now)
	if stale.Status != StatusOpen {
		t.Fatalf("stale release must reset: %+v", stale)
	}
}

func TestMissingRequiredEdges(t *testing.T) {
	empty := ExtractionSnapshot{RequiredFields: []string{"applicant"}}
	if got := empty.MissingRequired(nil); len(got) != 1 {
		t.Fatalf("no fields at all: got %v, want [applicant]", got)
	}
	whitespace := ExtractionSnapshot{
		Fields:         map[string]FieldValue{"applicant": {Value: "   ", Status: "extracted"}},
		RequiredFields: []string{"applicant"},
	}
	if got := whitespace.MissingRequired(nil); len(got) != 1 {
		t.Fatalf("whitespace value counts as missing: %v", got)
	}
	zeroConf := ExtractionSnapshot{
		Fields:         map[string]FieldValue{"outcome": {Value: "recognized", Confidence: 0, Status: "low_confidence"}},
		RequiredFields: []string{"outcome"},
	}
	if got := zeroConf.MissingRequired(nil); len(got) != 0 {
		t.Fatalf("present-but-unconfident value is not missing: %v", got)
	}
}
