package broker

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

type pairJoinBody struct {
	JoinID  string
	Session string
	Pub     string
	Name    string
}

type joinDecisionBody struct {
	Decision string
	Pub      string
}

var (
	allowedJoinLinkKeys     = map[string]bool{"rotate": true}
	allowedPairJoinKeys     = map[string]bool{"join_id": true, "session": true, "pub": true, "name": true}
	allowedJoinDecisionKeys = map[string]bool{"decision": true, "pub": true}
)

func isRawJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func parseOptStrictString(fields map[string]json.RawMessage, key string) (string, error) {
	raw, ok := fields[key]
	if !ok || isRawJSONNull(raw) {
		return "", nil
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", errors.New("expected string")
	}
	return out, nil
}

func hasSpaceOrFormatRune(s string) bool {
	for _, r := range s {
		if protocol.IsSpaceOrFormatRune(r) {
			return true
		}
	}
	return false
}

func decodeJoinLinkBody(r *http.Request) (bool, error) {
	if r.Body == nil {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJoinLinkBodyBytes+1))
	if err != nil || len(raw) > maxJoinLinkBodyBytes {
		return false, io.ErrUnexpectedEOF
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return false, nil
	}
	fields, err := protocol.ParseStrictJSONObject(raw, allowedJoinLinkKeys)
	if err != nil {
		return false, err
	}
	v, ok := fields["rotate"]
	if !ok || isRawJSONNull(v) {
		return false, nil
	}
	var rotate bool
	if err := json.Unmarshal(v, &rotate); err != nil {
		return false, errors.New("rotate must be boolean")
	}
	return rotate, nil
}

func decodePairJoinBody(r *http.Request) (pairJoinBody, error) {
	if r.Body == nil {
		return pairJoinBody{}, io.ErrUnexpectedEOF
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		return pairJoinBody{}, io.ErrUnexpectedEOF
	}
	fields, err := protocol.ParseStrictJSONObject(raw, allowedPairJoinKeys)
	if err != nil {
		return pairJoinBody{}, err
	}
	var out pairJoinBody
	if out.JoinID, err = parseOptStrictString(fields, "join_id"); err != nil {
		return pairJoinBody{}, err
	}
	if out.Session, err = parseOptStrictString(fields, "session"); err != nil {
		return pairJoinBody{}, err
	}
	if out.Pub, err = parseOptStrictString(fields, "pub"); err != nil {
		return pairJoinBody{}, err
	}
	if out.Name, err = parseOptStrictString(fields, "name"); err != nil {
		return pairJoinBody{}, err
	}
	return out, nil
}

func decodeJoinDecisionBody(r *http.Request) (joinDecisionBody, error) {
	if r.Body == nil {
		return joinDecisionBody{}, io.ErrUnexpectedEOF
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil || len(raw) > maxRequestBody {
		return joinDecisionBody{}, io.ErrUnexpectedEOF
	}
	fields, err := protocol.ParseStrictJSONObject(raw, allowedJoinDecisionKeys)
	if err != nil {
		return joinDecisionBody{}, err
	}
	var out joinDecisionBody
	if out.Decision, err = parseOptStrictString(fields, "decision"); err != nil {
		return joinDecisionBody{}, err
	}
	if out.Pub, err = parseOptStrictString(fields, "pub"); err != nil {
		return joinDecisionBody{}, err
	}
	return out, nil
}
