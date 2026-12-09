package atx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxCredentialBytes is the longest credential this package reads.
	MaxCredentialBytes = 64 * 1024
	// maxCredentialDepth bounds how deeply a credential may nest arrays and
	// objects.
	maxCredentialDepth = 32
)

// The errors SignedBytes returns. Each wraps one of these four, and the
// verifier names its refusal by which one.
var (
	// ErrParse is the error of input that is not one JSON text with one
	// reading: it is not JSON, is not valid UTF-8, is too long or too deep,
	// or has an object that names a member twice, where two names that differ
	// only by case are the same name.
	ErrParse = errors.New("the input is not a JSON text with one reading")
	// ErrNotCredential is the error of a JSON text that is not a trust
	// credential: it is not an object, has no atcVersion, or carries a member
	// of a revocation list.
	ErrNotCredential = errors.New("the input is not a trust credential")
	// ErrUnsupportedVersion is the error of a credential of a version this
	// package has no signed form for.
	ErrUnsupportedVersion = errors.New("the credential's version is not supported")
	// ErrMalformed is the error of a credential with a member the signed
	// bytes cover that is absent or of the wrong form.
	ErrMalformed = errors.New("the credential is malformed")
)

// strictParse reads data as one JSON value: nil, bool, string, json.Number,
// []any or map[string]any. It refuses what ErrParse names. A member name is
// compared after foldName, at every depth, so a pair such as trustLevel and
// TRUSTLEVEL is refused before any member is read. A reader that folds names
// and a reader that does not would otherwise read two credentials from one
// text.
func strictParse(data []byte) (any, error) {
	if len(data) > MaxCredentialBytes {
		return nil, fmt.Errorf("%w: it is longer than %d bytes", ErrParse, MaxCredentialBytes)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: it is not valid UTF-8", ErrParse)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("%w: it is not JSON", ErrParse)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := parseValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: data follows the value", ErrParse)
	}
	return value, nil
}

func parseValue(dec *json.Decoder, depth int) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrParse, err)
	}
	switch t := tok.(type) {
	case json.Delim:
		if depth >= maxCredentialDepth {
			return nil, fmt.Errorf("%w: arrays and objects nest deeper than %d levels", ErrParse, maxCredentialDepth)
		}
		if t == '[' {
			values := []any{}
			for dec.More() {
				value, err := parseValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				values = append(values, value)
			}
			if _, err := dec.Token(); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrParse, err)
			}
			return values, nil
		}
		members := map[string]any{}
		folded := map[string]string{}
		for dec.More() {
			nameTok, err := dec.Token()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrParse, err)
			}
			name, _ := nameTok.(string)
			if err := checkString(name); err != nil {
				return nil, err
			}
			fold := foldName(name)
			if first, seen := folded[fold]; seen {
				return nil, fmt.Errorf("%w: duplicate member %q (first written %q)", ErrParse, name, first)
			}
			folded[fold] = name
			if members[name], err = parseValue(dec, depth+1); err != nil {
				return nil, err
			}
		}
		if _, err := dec.Token(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrParse, err)
		}
		return members, nil
	case string:
		if err := checkString(t); err != nil {
			return nil, err
		}
		return t, nil
	default:
		// json.Number, bool and nil.
		return tok, nil
	}
}

// checkString refuses a string that holds U+FFFD. The JSON decoder writes
// that character for an escape of half a surrogate pair, which other readers
// keep as it is, so the two would sign different bytes. No credential needs
// the character, so it is refused wherever it came from.
func checkString(s string) error {
	if strings.ContainsRune(s, utf8.RuneError) {
		return fmt.Errorf("%w: a string holds U+FFFD or an escape of half a surrogate pair", ErrParse)
	}
	return nil
}

// foldName folds a member name the way a reader that ignores case folds it:
// each letter to its lower case, and the two letters outside ASCII that fold
// onto ASCII letters (the Kelvin sign and the long s) to k and s.
func foldName(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u212a':
			return 'k'
		case '\u017f':
			return 's'
		}
		return unicode.ToLower(r)
	}, s)
}
