// Package barrierquill explores crash states of a small, in-memory filesystem.
package barrierquill

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxScenarioBytes = 1 << 20
	MaxSteps         = 128
	MaxEvents        = 512
	MaxInodes        = 96
	MaxBlocks        = 256
	MaxBlockBytes    = 64
	MaxStates        = 100_000
)

type Device struct {
	Blocks     int `json:"blocks"`
	BlockBytes int `json:"block_bytes"`
}

// Data accepts UTF-8 text or arbitrary bytes in lowercase or uppercase hex.
type Data struct {
	Text *string `json:"text,omitempty"`
	Hex  *string `json:"hex,omitempty"`
}

func (d Data) decode(max int) (string, error) {
	if d.Text != nil && d.Hex != nil {
		return "", errors.New("choose either text or hex data")
	}
	if d.Text != nil {
		if len(*d.Text) > max || !utf8.ValidString(*d.Text) {
			return "", errors.New("text exceeds device capacity or is invalid UTF-8")
		}
		return *d.Text, nil
	}
	if d.Hex != nil {
		if len(*d.Hex) > 2*max {
			return "", errors.New("hex exceeds device capacity")
		}
		value, err := hex.DecodeString(*d.Hex)
		return string(value), err
	}
	return "", nil
}

type Initial struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Data
}

type Operation struct {
	Op     string `json:"op"`
	Path   string `json:"path,omitempty"`
	To     string `json:"to,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Data
}

// Invariant applies at or after From, through Through when supplied.
// A file with no Versions accepts any bytes, including an empty content.
type Invariant struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	From     int    `json:"from,omitempty"`
	Through  *int   `json:"through,omitempty"`
	Versions []Data `json:"versions,omitempty"`
}

type Scenario struct {
	Version    int         `json:"version"`
	Ordering   string      `json:"ordering"`
	Device     Device      `json:"device"`
	Initial    []Initial   `json:"initial,omitempty"`
	Operations []Operation `json:"operations"`
	CrashAfter []int       `json:"crash_after,omitempty"`
	Assert     []Invariant `json:"assert"`
}

// Decode reads a case with a bounded UTF-8 JSON representation.
func Decode(r io.Reader) (Scenario, error) {
	var scenario Scenario
	err := decodeJSON(r, MaxScenarioBytes, &scenario)
	return scenario, err
}

func decodeJSON(r io.Reader, limit int, destination any) error {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return err
	}
	if len(data) > limit || !utf8.Valid(data) {
		return fmt.Errorf("expected at most %d bytes of UTF-8 JSON", limit)
	}
	shape := json.NewDecoder(bytes.NewReader(data))
	shape.UseNumber()
	if err := checkKeys(shape, 0); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("expected exactly one JSON value")
	}
	return nil
}

func checkKeys(decoder *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("JSON nesting limit exceeded")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for decoder.More() {
			name, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := name.(string)
			if !ok || !asciiMember(key) || seen[key] {
				return fmt.Errorf("repeated or invalid JSON member %q", name)
			}
			seen[key] = true
			if err := checkKeys(decoder, depth+1); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := checkKeys(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = decoder.Token()
	return err
}

func asciiMember(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		if b := key[i]; b != '_' && (b < 'a' || b > 'z') {
			return false
		}
	}
	return true
}

func checkPath(name string) bool {
	if name == "/" {
		return true
	}
	if len(name) < 2 || len(name) > 192 || name[0] != '/' || path.Clean(name) != name {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("/._-", c)) {
			return false
		}
	}
	return true
}

func crashPoints(s Scenario) ([]int, error) {
	if len(s.CrashAfter) == 0 {
		points := make([]int, len(s.Operations)+1)
		for i := range points {
			points[i] = i
		}
		return points, nil
	}
	points := slices.Clone(s.CrashAfter)
	slices.Sort(points)
	if points[0] < 0 || points[len(points)-1] > len(s.Operations) ||
		len(slices.Compact(slices.Clone(points))) != len(points) {
		return nil, errors.New("crash_after must contain unique prefix lengths in range")
	}
	return points, nil
}

type check struct {
	invariant Invariant
	versions  []string
}

func validate(s Scenario) ([]int, []check, error) {
	if s.Version != 1 || (s.Ordering != "writeback" && s.Ordering != "ordered") {
		return nil, nil, errors.New("expected version 1 and ordering writeback or ordered")
	}
	d := s.Device
	if d.Blocks < 1 || d.Blocks > MaxBlocks || d.BlockBytes < 1 || d.BlockBytes > MaxBlockBytes {
		return nil, nil, errors.New("device requires 1..256 blocks with 1..64 bytes per block")
	}
	if len(s.Initial) >= MaxInodes || len(s.Operations) > MaxSteps || len(s.Assert) < 1 || len(s.Assert) > 32 {
		return nil, nil, errors.New("expected at most 95 initial nodes, 128 operations and 1..32 assertions")
	}
	if len(s.CrashAfter) > len(s.Operations)+1 {
		return nil, nil, errors.New("too many crash prefixes")
	}
	if err := validateShape(s); err != nil {
		return nil, nil, err
	}
	points, err := crashPoints(s)
	if err != nil {
		return nil, nil, err
	}
	var checks []check
	ids := make(map[string]bool)
	for _, a := range s.Assert {
		if a.ID == "" || len(a.ID) > 96 || ids[a.ID] || !checkPath(a.Path) ||
			(a.Kind != "file" && a.Kind != "dir" && a.Kind != "missing") ||
			a.From < 0 || a.From > len(s.Operations) || (a.Through != nil && (*a.Through < a.From || *a.Through > len(s.Operations))) ||
			len(a.Versions) > 8 || (a.Kind != "file" && len(a.Versions) != 0) {
			return nil, nil, fmt.Errorf("invalid assertion %q", a.ID)
		}
		ids[a.ID] = true
		c := check{invariant: a}
		for _, data := range a.Versions {
			v, err := data.decode(d.Blocks * d.BlockBytes)
			if err != nil {
				return nil, nil, fmt.Errorf("assertion %q: %w", a.ID, err)
			}
			c.versions = append(c.versions, v)
		}
		if !slices.ContainsFunc(points, func(n int) bool { return a.From <= n && (a.Through == nil || n <= *a.Through) }) {
			return nil, nil, fmt.Errorf("assertion %q applies at no configured crash point", a.ID)
		}
		checks = append(checks, c)
	}
	return points, checks, nil
}

func validateShape(s Scenario) error {
	maxData := s.Device.Blocks * s.Device.BlockBytes
	payloadBytes := 0
	count := func(d Data) bool {
		if d.Text != nil {
			if len(*d.Text) > maxData {
				return false
			}
			payloadBytes += len(*d.Text)
		}
		if d.Hex != nil {
			if len(*d.Hex) > 2*maxData {
				return false
			}
			payloadBytes += len(*d.Hex)
		}
		return payloadBytes <= MaxScenarioBytes
	}
	for _, f := range s.Initial {
		if len(f.Path) > 192 || len(f.Kind) > 8 || !count(f.Data) {
			return errors.New("initial path, kind or data exceeds format limits")
		}
	}
	for _, op := range s.Operations {
		if len(op.Path) > 192 || len(op.To) > 192 || len(op.Op) > 16 || !count(op.Data) {
			return errors.New("operation path, name or data exceeds format limits")
		}
	}
	for _, check := range s.Assert {
		if len(check.ID) > 96 || len(check.Path) > 192 || len(check.Kind) > 8 || len(check.Versions) > 8 {
			return errors.New("assertion identifier, path, kind or version count exceeds format limits")
		}
		for _, version := range check.Versions {
			if !count(version) {
				return errors.New("assertion versions exceed data limits")
			}
		}
	}
	return nil
}
