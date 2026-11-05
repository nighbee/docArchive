package infrastructure

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"docarchive/internal/modules/extraction/domain"
)

// LoadCalibrationFile reads the top-level `calibration:` section of a
// thresholds.yaml (as written by cmd/calibrate) for calibrated routing
// (EXTRACT_CALIBRATION_FILE). It returns nil (calibration off, today's
// routing) when path is empty, the file has no calibration section, the
// section says `enabled: false`, or it carries no curve/field data. An
// explicit `enabled: true` is honoured; without an `enabled` key a generated
// section (curves present) is used, since pointing EXTRACT_CALIBRATION_FILE
// at the file is already the opt-in. Malformed content is an error (the
// worker refuses to start rather than routing on a half-read curve).
func LoadCalibrationFile(path string) (*domain.CalibrationReport, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("calibration file: %w", err)
	}
	rep, err := ParseCalibrationYAML(b)
	if err != nil {
		return nil, fmt.Errorf("calibration file %s: %w", path, err)
	}
	return rep, nil
}

var curveKnotRe = regexp.MustCompile(`\[\s*([-+0-9.eE]+)\s*,\s*([-+0-9.eE]+)\s*\]`)

// ParseCalibrationYAML parses the calibration section. Only the subset of
// YAML that cmd/calibrate emits is supported (two-space indentation, scalar
// values, inline [[x, y], ...] curves, # comments); see LoadCalibrationFile
// for the enable rules.
func ParseCalibrationYAML(b []byte) (*domain.CalibrationReport, error) {
	rep := domain.CalibrationReport{Fields: map[string]domain.FieldCalibration{}}
	enabled := ""
	inSection, section, field := false, "", ""
	hasData := false
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		raw := sc.Text()
		line := stripComment(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if strings.HasPrefix(line[indent:], "\t") {
			return nil, fmt.Errorf("line %d: tabs are not supported", lineNo)
		}
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			if inSection {
				return nil, fmt.Errorf("line %d: expected key: value", lineNo)
			}
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if indent == 0 {
			inSection = key == "calibration"
			continue
		}
		if !inSection {
			continue
		}
		switch {
		case indent == 2:
			section, field = "", ""
			switch key {
			case "enabled":
				enabled = strings.ToLower(val)
				if enabled != "true" && enabled != "false" {
					return nil, fmt.Errorf("line %d: enabled must be true or false", lineNo)
				}
			case "global_threshold":
				v, err := parseUnit(val, 1)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", lineNo, err)
				}
				rep.GlobalThreshold = v
			case "precision_target":
				v, err := parseUnit(val, 1)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", lineNo, err)
				}
				rep.PrecisionTarget = v
			case "min_support", "samples":
				n, err := strconv.Atoi(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: %s: %w", lineNo, key, err)
				}
				if key == "samples" {
					rep.Samples = n
				} else {
					rep.MinSupport = n
				}
			case "global", "fields":
				section = key
			}
		case indent == 4 && section == "global":
			if key == "curve" {
				c, err := parseCurve(val)
				if err != nil {
					return nil, fmt.Errorf("line %d: global curve: %w", lineNo, err)
				}
				rep.Global = c
				hasData = hasData || len(c.Points) > 0
			}
		case indent == 4 && section == "fields":
			if val != "" {
				return nil, fmt.Errorf("line %d: field %q must be a mapping", lineNo, key)
			}
			field = key
			rep.Fields[field] = domain.FieldCalibration{}
			hasData = true
		case indent == 6 && section == "fields" && field != "":
			fc := rep.Fields[field]
			if err := setFieldKey(&fc, key, val); err != nil {
				return nil, fmt.Errorf("line %d: fields.%s.%s: %w", lineNo, field, key, err)
			}
			rep.Fields[field] = fc
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if enabled == "false" || (enabled == "" && !hasData) {
		return nil, nil
	}
	for name, fc := range rep.Fields {
		if fc.Threshold.Threshold <= 0 {
			return nil, fmt.Errorf("fields.%s: threshold missing", name)
		}
	}
	return &rep, nil
}

func setFieldKey(fc *domain.FieldCalibration, key, val string) error {
	switch key {
	case "threshold":
		v, err := parseUnit(val, domain.NeverAutoApprove)
		if err != nil {
			return err
		}
		fc.Threshold.Threshold = v
	case "support":
		n, err := strconv.Atoi(val)
		if err != nil {
			return err
		}
		fc.Threshold.Support = n
	case "precision":
		v, err := parseUnit(val, 1)
		if err != nil {
			return err
		}
		fc.Threshold.Precision = v
	case "review_rate":
		v, err := parseUnit(val, 1)
		if err != nil {
			return err
		}
		fc.Threshold.ReviewRate = v
	case "fallback", "attainable":
		v, err := strconv.ParseBool(val)
		if err != nil {
			return err
		}
		if key == "fallback" {
			fc.Threshold.Fallback = v
		} else {
			fc.Threshold.Attainable = v
		}
	case "curve":
		c, err := parseCurve(val)
		if err != nil {
			return err
		}
		fc.Calibrator = c
	}
	return nil
}

// parseUnit parses a float in [0, max].
func parseUnit(s string, max float64) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	if v < 0 || v > max {
		return 0, fmt.Errorf("value %v outside [0, %v]", v, max)
	}
	return v, nil
}

// parseCurve parses "[[x, y], [x, y]]" (or "[]") into a monotone calibrator.
func parseCurve(s string) (domain.Calibrator, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return domain.Calibrator{}, errors.New("curve must be an inline list [[x, y], ...]")
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return domain.Calibrator{}, nil
	}
	ms := curveKnotRe.FindAllStringSubmatch(inner, -1)
	if len(ms) == 0 {
		return domain.Calibrator{}, errors.New("malformed curve")
	}
	if rest := strings.TrimSpace(strings.ReplaceAll(curveKnotRe.ReplaceAllString(inner, ""), ",", "")); rest != "" {
		return domain.Calibrator{}, fmt.Errorf("malformed curve near %q", rest)
	}
	pts := make([]domain.CalibrationPoint, 0, len(ms))
	for i, m := range ms {
		x, err1 := parseUnit(m[1], 1)
		y, err2 := parseUnit(m[2], 1)
		if err1 != nil || err2 != nil {
			return domain.Calibrator{}, fmt.Errorf("knot %d: values must be in [0, 1]", i)
		}
		if i > 0 && (x <= pts[i-1].X || y < pts[i-1].Y) {
			return domain.Calibrator{}, fmt.Errorf("knot %d: curve must have increasing x and non-decreasing y", i)
		}
		pts = append(pts, domain.CalibrationPoint{X: x, Y: y})
	}
	return domain.Calibrator{Points: pts}, nil
}

// stripComment drops a # comment (no quoting in the generated format).
func stripComment(s string) string {
	if i := strings.IndexByte(s, '#'); i >= 0 {
		return s[:i]
	}
	return s
}
