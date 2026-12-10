package cli

import "testing"

func TestComputeJoinSASv2CrossPlatformVector(t *testing.T) {
	// Shared vector verified identically in Android BundleJoinTest.kt.
	const (
		session     = "test-session-12345678"
		pub         = "test-pub-key"
		brokerNonce = "0123456789abcdef0123456789abcdef"
		want        = "1303 43"
	)
	if got := ComputeJoinSAS(session, pub, brokerNonce); got != want {
		t.Fatalf("ComputeJoinSAS v2 = %q, want %q", got, want)
	}
	// Changing broker_nonce changes the derived SAS so offline grinding without server submission is impossible.
	if other := ComputeJoinSAS(session, pub, "fedcba9876543210fedcba9876543210"); other == want {
		t.Fatalf("ComputeJoinSAS must depend on broker_nonce, got identical %q", other)
	}
}
