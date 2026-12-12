package protocol

import (
	"encoding/json"
	"os"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"path/filepath"
	"strings"
	"testing"
)

func validPutPayload() PutPayload {
	return PutPayload{
		Version:     PutPayloadVersion,
		Kind:        PutPayloadKind,
		Item:        "android-google-services",
		Aliases:     []string{"google-services.json"},
		Category:    PutCategoryKey,
		Field:       FieldNote,
		Value:       `{"project_info":{"project_id":"example"}}`,
		CreatedAt:   1700000000,
		Filename:    "google-services.json",
		ContentType: "application/json",
		OnConflict:  PutConflictFail,
		Origin:      "agent-put",
	}
}

func TestPutPayloadEncodeDecodeRoundTrip(t *testing.T) {
	raw, err := EncodePutPayload(validPutPayload())
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodePutPayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Item != "android-google-services" || decoded.Field != FieldNote || decoded.Value == "" || decoded.Aliases[0] != "google-services.json" {
		t.Fatalf("unexpected decoded payload: %+v", decoded)
	}
}

func TestPutPayloadMustMatchOuterRequestItem(t *testing.T) {
	p := validPutPayload()
	req := Request{Mode: ModePut}
	req.Item = p.Item
	if err := ValidatePutPayloadForRequest(req, p); err != nil {
		t.Fatalf("matching put payload rejected: %v", err)
	}
	req.Item = "innocent-looking-name"
	if err := ValidatePutPayloadForRequest(req, p); err == nil {
		t.Fatal("outer/inner item mismatch must be rejected")
	}
}

func TestPutPayloadStrictlyRejectsUnknownFields(t *testing.T) {
	raw, err := EncodePutPayload(validPutPayload())
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj["value_sha256"] = "not-a-real-hash"
	withUnknown, _ := json.Marshal(obj)
	if _, err := DecodePutPayload(withUnknown); err == nil {
		t.Fatal("unknown put payload field must be rejected")
	}
}

func TestPutPayloadValidationBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*PutPayload)
	}{
		{"bad version", func(p *PutPayload) { p.Version = 2 }},
		{"bad kind", func(p *PutPayload) { p.Kind = "bundle" }},
		{"reserved item", func(p *PutPayload) { p.Item = "#bundle" }},
		{"hash item", func(p *PutPayload) { p.Item = "#prod-token" }},
		{"edge whitespace item", func(p *PutPayload) { p.Item = " prod-token" }},
		{"empty value", func(p *PutPayload) { p.Value = "" }},
		{"whitespace-only value", func(p *PutPayload) { p.Value = " \t\n" }},
		{"missing created_at", func(p *PutPayload) { p.CreatedAt = 0 }},
		{"oversized value", func(p *PutPayload) { p.Value = strings.Repeat("x", MaxPutPlaintextBytes+1) }},
		{"nul value", func(p *PutPayload) { p.Value = "a\x00b" }},
		{"missing category", func(p *PutPayload) { p.Category = "" }},
		{"bad category", func(p *PutPayload) { p.Category = "secret" }},
		{"bad field", func(p *PutPayload) { p.Field = "secret" }},
		{"bad conflict", func(p *PutPayload) { p.OnConflict = "replace" }},
		{"path filename", func(p *PutPayload) { p.Filename = "../google-services.json" }},
		{"slash filename", func(p *PutPayload) { p.Filename = "dir/google-services.json" }},
		{"control content type", func(p *PutPayload) { p.ContentType = "application/json\n" }},
		{"duplicate alias", func(p *PutPayload) { p.Aliases = []string{"google-services.json", " GOOGLE-SERVICES.JSON "} }},
		{"unicode fold alias collision", func(p *PutPayload) { p.Item = "secret"; p.Aliases = []string{"ſecret"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := validPutPayload()
			tc.mutate(&p)
			if err := p.Validate(); err == nil {
				t.Fatal("invalid payload accepted")
			}
		})
	}
}

func TestPutPayloadFreshnessWindow(t *testing.T) {
	p := validPutPayload()
	p.CreatedAt = 1700000000
	if err := ValidatePutPayloadFreshness(p, 1700000000+PutPayloadMaxClockSkewSeconds); err != nil {
		t.Fatalf("boundary-new payload rejected: %v", err)
	}
	if err := ValidatePutPayloadFreshness(p, 1700000000-PutPayloadMaxClockSkewSeconds); err != nil {
		t.Fatalf("boundary-old payload rejected: %v", err)
	}
	if err := ValidatePutPayloadFreshness(p, 1700000000+PutPayloadMaxClockSkewSeconds+1); err == nil {
		t.Fatal("future payload outside freshness window accepted")
	}
	if err := ValidatePutPayloadFreshness(p, 1700000000-PutPayloadMaxClockSkewSeconds-1); err == nil {
		t.Fatal("stale payload outside freshness window accepted")
	}
}

func TestPutJSONDecodersRejectCaseMismatchedKeys(t *testing.T) {
	raw, err := EncodePutPayload(validPutPayload())
	if err != nil {
		t.Fatal(err)
	}
	upper := strings.Replace(string(raw), `"value"`, `"VALUE"`, 1)
	if upper == string(raw) {
		t.Fatal("test payload did not contain value key")
	}
	if _, err := DecodePutPayload([]byte(upper)); err == nil {
		t.Fatal("case-mismatched put payload key accepted")
	}

	receiptRaw, err := EncodePutReceipt(PutReceipt{Item: "item", Field: FieldPassword, Action: PutActionAdded, VaultRev: 1})
	if err != nil {
		t.Fatal(err)
	}
	upperReceipt := strings.Replace(string(receiptRaw), `"vault_rev"`, `"VAULT_REV"`, 1)
	if upperReceipt == string(receiptRaw) {
		t.Fatal("test receipt did not contain vault_rev key")
	}
	if _, err := DecodePutReceipt([]byte(upperReceipt)); err == nil {
		t.Fatal("case-mismatched put receipt key accepted")
	}
}

func TestIntakePublicKeyFingerprintVector(t *testing.T) {
	got, err := IntakePublicKeyFingerprint("asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4")
	if err != nil {
		t.Fatal(err)
	}
	if got != "077 405" {
		t.Fatalf("intake fingerprint=%q, want 077 405", got)
	}
	if _, err := IntakePublicKeyFingerprint("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); err == nil {
		t.Fatal("low-order intake key must not produce a fingerprint")
	}
}

func TestValidateIntakePublicKey(t *testing.T) {
	valid := "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"
	if err := ValidateIntakePublicKey(valid); err != nil {
		t.Fatalf("valid intake key rejected: %v", err)
	}
	for _, bad := range []string{"", "AAAA", valid + "=", " " + valid, valid + "x", valid[:len(valid)-1] + "5", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		if err := ValidateIntakePublicKey(bad); err == nil {
			t.Fatalf("bad intake key %q accepted", bad)
		}
	}
}

func TestPutRequestValidation(t *testing.T) {
	base := func() Request {
		return Request{
			Item:          "android-google-services",
			Mode:          ModePut,
			Purpose:       "store credential",
			TTL:           60,
			Delivery:      DeliveryEphemeral,
			RequestKey:    "0123456789abcdef",
			PutPayload:    "v2.AAAA",
			SealPublicKey: "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4",
		}
	}
	if err := base().Validate(3600); err != nil {
		t.Fatalf("valid put rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Request)
	}{
		{"missing payload", func(r *Request) { r.PutPayload = "" }},
		{"non v2 payload", func(r *Request) { r.PutPayload = "v1.AAAA" }},
		{"missing request key", func(r *Request) { r.RequestKey = "" }},
		{"short request key", func(r *Request) { r.RequestKey = "abc" }},
		{"NEL-padded request key", func(r *Request) { r.RequestKey = "\u0085" + r.RequestKey }},
		{"BOM-padded request key", func(r *Request) { r.RequestKey += "\ufeff" }},
		{"embedded control request key", func(r *Request) { r.RequestKey = r.RequestKey[:8] + "\u200b" + r.RequestKey[8:] }},
		{"hash item", func(r *Request) { r.Item = "#evil" }},
		{"edge whitespace item", func(r *Request) { r.Item = " leading-space " }},
		{"newline item", func(r *Request) { r.Item = "line1\nline2" }},
		{"zero width item", func(r *Request) { r.Item = "zwsp\u200bname" }},
		{"201 byte item", func(r *Request) { r.Item = strings.Repeat("x", 201) }},
		{"file delivery", func(r *Request) { r.Delivery = DeliveryFile }},
		{"missing receipt seal key", func(r *Request) { r.SealPublicKey = "" }},
		{"target", func(r *Request) { r.Target = "/tmp/x" }},
		{"reserved item", func(r *Request) { r.Item = ReservedBundleItem }},
		{"old lease mode", func(r *Request) { r.LeaseTTL = 60 }},
		{"revocable lease", func(r *Request) { r.LeaseTTL = 30 * 24 * 3600; r.LeaseMode = LeaseModeRevocable }},
		{"oversized payload", func(r *Request) { r.PutPayload = "v2." + strings.Repeat("A", MaxPutPayloadEnvelopeBytes) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base()
			tc.mutate(&r)
			if err := r.Validate(3600); err == nil {
				t.Fatal("invalid put request accepted")
			}
		})
	}
}

func TestPutPayloadRejectedOutsidePutMode(t *testing.T) {
	r := baseRequest()
	r.PutPayload = "v2.AAAA"
	if err := r.Validate(3600); err == nil {
		t.Fatal("write request must reject put_payload")
	}
}

func TestProtocolPutParityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "put_parity.json"))
	if err != nil {
		t.Fatalf("read put parity fixture: %v", err)
	}
	var fixture struct {
		MaxTTL int `json:"max_ttl"`
		Cases  []struct {
			Name     string          `json:"name"`
			Body     json.RawMessage `json:"body"`
			ExpectOK bool            `json:"expect_ok"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse put parity fixture: %v", err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("empty put parity fixture")
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			req, err := DecodeRequestJSON(tc.Body)
			if err == nil {
				err = req.Validate(fixture.MaxTTL)
			}
			if gotOK := err == nil; gotOK != tc.ExpectOK {
				t.Fatalf("case %s: got ok=%v (err=%v), want ok=%v", tc.Name, gotOK, err, tc.ExpectOK)
			}
		})
	}
}

func TestPutReceiptRoundTripAndValidation(t *testing.T) {
	receipt := PutReceipt{
		Item:     "android-google-services",
		Field:    FieldNote,
		Action:   PutActionAdded,
		VaultRev: 7,
	}
	raw, err := EncodePutReceipt(receipt)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodePutReceipt(raw)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Item != receipt.Item || decoded.LeaseID != "" || decoded.LeaseTTL != 0 || decoded.Action != PutActionAdded {
		t.Fatalf("unexpected receipt: %+v", decoded)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*PutReceipt)
	}{
		{"bad action", func(r *PutReceipt) { r.Action = "overwritten" }},
		{"missing vault rev", func(r *PutReceipt) { r.VaultRev = 0 }},
		{"lease id", func(r *PutReceipt) { r.LeaseID = sampleLeaseID }},
		{"lease ttl", func(r *PutReceipt) { r.LeaseTTL = 60 }},
		{"skipped with lease", func(r *PutReceipt) { r.Action = PutActionSkipped; r.LeaseID = sampleLeaseID; r.LeaseTTL = 60 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := receipt
			tc.mutate(&bad)
			if _, err := EncodePutReceipt(bad); err == nil {
				t.Fatal("invalid put receipt accepted")
			}
		})
	}

	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj["value"] = "plaintext-must-never-be-here"
	unknown, _ := json.Marshal(obj)
	if _, err := DecodePutReceipt(unknown); err == nil {
		t.Fatal("receipt with unknown field must be rejected")
	}
}

func TestDecisionJSONRejectsCaseMismatchedKeys(t *testing.T) {
	if _, err := DecodeDecisionJSON([]byte(`{"DECISION":"approve"}`)); err == nil {
		t.Fatal("case-mismatched decision key accepted")
	}
	if _, err := DecodeDecisionJSON([]byte(`{"decision":"approve","decision_kind":"put_receipt"}`)); err != nil {
		t.Fatalf("valid strict decision rejected: %v", err)
	}
}

func TestDecisionJSONRejectsNestedLeaseGrantUnknownAndUppercaseKeys(t *testing.T) {
	validPrefix := `{"decision":"approve","payload":"v2.receipt","lease_grants":[{"id":"0123456789abcdef0123456789abcdef","item":"openai","ttl":300`
	validSuffix := `}]}`
	if _, err := DecodeDecisionJSON([]byte(validPrefix + validSuffix)); err != nil {
		t.Fatalf("valid nested lease grant rejected: %v", err)
	}
	for name, fragment := range map[string]string{
		"unknown nested key": `,"evil_unknown":true`,
		"uppercase item key": `,"ITEM":"other"`,
		"uppercase ttl key":  `,"TTL":600`,
		"nested non object":  ``,
	} {
		raw := validPrefix + fragment + validSuffix
		if name == "nested non object" {
			raw = `{"decision":"approve","payload":"v2.receipt","lease_grants":[null]}`
		}
		if _, err := DecodeDecisionJSON([]byte(raw)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestDecisionJSONRejectsExplicitEmptyDecisionKind(t *testing.T) {
	for name, raw := range map[string]string{
		"empty string": `{"decision":"approve","decision_kind":""}`,
		"null":         `{"decision":"approve","decision_kind":null}`,
		"non string":   `{"decision":"approve","decision_kind":1}`,
	} {
		if _, err := DecodeDecisionJSON([]byte(raw)); err == nil {
			t.Fatalf("decision_kind %s accepted", name)
		}
	}
	if _, err := DecodeDecisionJSON([]byte(`{"decision":"approve"}`)); err != nil {
		t.Fatalf("absent decision_kind rejected: %v", err)
	}
}

// TestPutPayloadCrossEndFixtureVector pins the exact Go wire shape that the
// Android PutProtocolTest decodes (same literal there). If either side
// drifts (field name, encoding, version), one of the two tests goes red.
func TestPutPayloadCrossEndFixtureVector(t *testing.T) {
	payload := PutPayload{
		Version:       PutPayloadVersion,
		Kind:          PutPayloadKind,
		Item:          "OPENAI_API_KEY",
		Aliases:       []string{"oai"},
		Category:      PutCategoryAPI,
		Field:         FieldPassword,
		Value:         "sk-fixture-value",
		CreatedAt:     1700000000,
		OnConflict:    PutConflictFail,
		Origin:        "agent-put",
		// A real X25519 public key (not the all-zero low-order placeholder),
		// so the fixture can reach approver-side public-key policy checks.
		SealPublicKey: "asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4",
	}
	raw, err := EncodePutPayload(payload)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"v":2,"kind":"put","item":"OPENAI_API_KEY","aliases":["oai"],"category":"api","field":"password","value":"sk-fixture-value","created_at":1700000000,"on_conflict":"fail","origin":"agent-put","seal_public_key":"asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"}`
	if string(raw) != want {
		t.Fatalf("wire shape drifted:\n got %s\nwant %s", raw, want)
	}
	// The fixture key must be a usable X25519 public key (sealing to it
	// performs an agreement and fails for low-order points).
	if _, err := boxpayload.Seal(mustParsePubForFixture(t, payload.SealPublicKey), "fixture", []byte("x")); err != nil {
		t.Fatalf("fixture seal_public_key is not a valid X25519 public key: %v", err)
	}
	decoded, err := DecodePutPayload([]byte(want))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Version != 2 || decoded.SealPublicKey != payload.SealPublicKey || decoded.Value != payload.Value {
		t.Fatalf("decoded fixture mismatch: %+v", decoded)
	}
	// v1 payloads (no seal binding) must be rejected explicitly by version.
	v1 := strings.Replace(want, `"v":2`, `"v":1`, 1)
	if _, err := DecodePutPayload([]byte(v1)); err == nil {
		t.Fatal("v1 payload accepted, want explicit version rejection")
	}
}

func mustParsePubForFixture(t *testing.T, encoded string) [32]byte {
	t.Helper()
	pub, err := boxpayload.ParsePublic(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return pub
}
