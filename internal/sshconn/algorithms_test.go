package sshconn

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestExplainPreservesAlgorithmNegotiationFailure(t *testing.T) {
	negotiation := &ssh.AlgorithmNegotiationError{
		What:                "client to server cipher",
		RequestedAlgorithms: []string{"too many authentication failures"},
	}
	wrapped := fmt.Errorf("ssh: handshake failed: %w", negotiation)
	var conn Conn
	if got := conn.explain(wrapped); got != wrapped || errors.Is(got, ErrAuthFailed) {
		t.Fatalf("explain = %v, want the original negotiation error", got)
	}
}

func TestCompatibleKeepsTheDefaultsFirstAndAddsTheWeakOnesAfter(t *testing.T) {
	compatible := CompatibleAlgorithms()
	defaults := ssh.SupportedAlgorithms()
	if compatible.Ciphers[0] != defaults.Ciphers[0] || compatible.KeyExchanges[0] != defaults.KeyExchanges[0] {
		t.Fatalf("the preferred algorithm changed: %q / %q", compatible.Ciphers[0], compatible.KeyExchanges[0])
	}
	for _, want := range []string{ssh.InsecureCipherTripleDESCBC, ssh.InsecureKeyExchangeDH1SHA1, ssh.InsecureHMACSHA196, ssh.KeyAlgoRSA} {
		found := slices.Contains(compatible.Ciphers, want) || slices.Contains(compatible.KeyExchanges, want) ||
			slices.Contains(compatible.MACs, want) || slices.Contains(compatible.HostKeys, want)
		if !found {
			t.Errorf("compatible mode lacks %s", want)
		}
	}
	if weak := compatible.Weak(); len(weak) < 4 {
		t.Fatalf("weak = %v", weak)
	}
	if (Algorithms{}).Weak() != nil || !(Algorithms{}).IsZero() {
		t.Fatal("the defaults offer nothing weak")
	}
}

func TestParseSortsNamesIntoTheirKindsInOrder(t *testing.T) {
	parsed, err := ParseAlgorithms("aes256-ctr, hmac-sha2-256  curve25519-sha256,aes128-ctr")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parsed.Ciphers, []string{"aes256-ctr", "aes128-ctr"}) ||
		!slices.Equal(parsed.MACs, []string{"hmac-sha2-256"}) ||
		!slices.Equal(parsed.KeyExchanges, []string{"curve25519-sha256"}) || parsed.HostKeys != nil {
		t.Fatalf("parsed %+v", parsed)
	}
	again, _ := ParseAlgorithms("aes256-ctr,aes256-ctr")
	if len(again.Ciphers) != 1 {
		t.Fatalf("a repeated name was kept twice: %v", again.Ciphers)
	}
}

func TestParseRefusesWhatItDoesNotKnow(t *testing.T) {
	_, err := ParseAlgorithms("aes256-ctr, aes-999-xyz")
	var unknown *UnknownAlgorithmError
	if !errors.As(err, &unknown) || unknown.Name != "aes-999-xyz" {
		t.Fatalf("err = %v", err)
	}
	if empty, err := ParseAlgorithms("  "); err != nil || !empty.IsZero() {
		t.Fatalf("blank list: %+v, %v", empty, err)
	}
}

// An RSA host key on file must still be offered with the SHA-1 signature as a
// last resort, or a server that can only sign that way has no common host-key
// algorithm with us; the modern SHA-2 variants stay first.
func TestAlgorithmsForKeepsSSHRSAAsTheLastResortForRSAKeys(t *testing.T) {
	got := algorithmsFor(ssh.KeyAlgoRSA)
	want := []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	if !slices.Equal(got, want) {
		t.Fatalf("RSA key algorithms = %v, want %v", got, want)
	}
	if got := algorithmsFor(ssh.KeyAlgoED25519); !slices.Equal(got, []string{ssh.KeyAlgoED25519}) {
		t.Fatalf("ed25519 key algorithms = %v", got)
	}
}

func TestHostKeyAlgorithmsPreferKnownKeysAndKeepDefaultAlternatives(t *testing.T) {
	known := algorithmsFor(ssh.KeyAlgoRSA)
	if got, err := hostKeyAlgorithms(nil, nil); got != nil || err != nil {
		t.Fatalf("new host, defaults: %v, %v", got, err)
	}
	wanted := []string{ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	if got, err := hostKeyAlgorithms(nil, wanted); err != nil || !slices.Equal(got, wanted) {
		t.Fatalf("new host, wanted: %v, %v", got, err)
	}
	defaults, err := hostKeyAlgorithms(known, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(defaults) < len(known) || !slices.Equal(defaults[:len(known)], known) {
		t.Fatalf("known algorithms should be preferred: %v", defaults)
	}
	for _, algorithm := range defaultHostKeys() {
		if !slices.Contains(defaults, algorithm) {
			t.Fatalf("default algorithm %q was dropped: %v", algorithm, defaults)
		}
	}
	if !slices.Contains(defaults, ssh.KeyAlgoED25519) {
		t.Fatalf("a server without the saved key type is unreachable: %v", defaults)
	}
	for index, algorithm := range defaults {
		if slices.Contains(defaults[:index], algorithm) {
			t.Fatalf("%q is offered twice: %v", algorithm, defaults)
		}
	}

	// The trusted RSA key is checked, and an old server that signs with SHA-1 is
	// still allowed because ssh-rsa was asked for.
	if got, err := hostKeyAlgorithms(known, wanted); err != nil || !slices.Equal(got, []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}) {
		t.Fatalf("known and wanted: %v, %v", got, err)
	}
	// A list that shares nothing with the trusted key is refused rather than
	// silently widened to the trusted key.
	if got, err := hostKeyAlgorithms(known, []string{ssh.KeyAlgoED25519}); !errors.As(err, new(*HostKeyAlgorithmError)) || got != nil {
		t.Fatalf("no overlap: %v, %v", got, err)
	}
}

// The default offer for a known RSA key keeps ssh-rsa after the SHA-2 variants,
// while a custom list that leaves ssh-rsa out still forbids it. A custom list
// that shares nothing with the key -- even with ssh-rsa present in the known
// set -- must not fall back to it.
func TestHostKeyAlgorithmsKeepSSHRSAReachableForAKnownRSAKey(t *testing.T) {
	known := algorithmsFor(ssh.KeyAlgoRSA)
	got, err := hostKeyAlgorithms(known, nil)
	if err != nil || len(got) < len(known) || !slices.Equal(got[:len(known)], known) {
		t.Fatalf("default offer for a known RSA key = %v, %v, want prefix %v", got, err, known)
	}
	if !slices.Contains(got, ssh.KeyAlgoRSA) {
		t.Fatalf("default offer leaves out ssh-rsa: %v", got)
	}
	if got, err := hostKeyAlgorithms(known, []string{ssh.KeyAlgoRSASHA256}); err != nil || !slices.Equal(got, []string{ssh.KeyAlgoRSASHA256}) {
		t.Fatalf("a custom list without ssh-rsa offered it: %v, %v", got, err)
	}
	if got, err := hostKeyAlgorithms(known, []string{ssh.KeyAlgoED25519}); !errors.As(err, new(*HostKeyAlgorithmError)) || got != nil {
		t.Fatalf("an unrelated custom list fell back to the known key: %v, %v", got, err)
	}
	// A list that leaves ssh-rsa out keeps it out, whatever is on file.
	if got, err := hostKeyAlgorithms(known, []string{ssh.KeyAlgoRSASHA256}); err != nil || slices.Contains(got, ssh.KeyAlgoRSA) {
		t.Fatalf("ssh-rsa offered although the list left it out: %v", got)
	}
}

func TestTrustedRSAHostKeyRespectsTheConfiguredAlgorithms(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	ed25519Key := newSigner(t)
	for _, tc := range []struct {
		name         string
		offerEd25519 bool
		hostKeys     []string
		want         string
	}{
		{"both keys, Ed25519 selected", true, []string{ssh.KeyAlgoED25519}, ""},
		{"RSA only, Ed25519 selected", false, []string{ssh.KeyAlgoED25519}, ""},
		{"both keys, host key selection cleared", true, nil, ssh.KeyAlgoRSASHA512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := startServer(t, func(s *testServer) {
				s.hostKey = rsaKey
				s.password = "pw"
				if tc.offerEd25519 {
					s.extraHostKeys = []ssh.Signer{ed25519Key}
				}
			})
			host, port := server.host()
			endpoint := EndpointKey(host, port)
			h := dial(t, server, func(c *Config) {
				keys, err := newHostKeys(c.KnownHostsPath)
				if err != nil {
					t.Fatal(err)
				}
				if err := keys.remember(endpoint, rsaKey.PublicKey()); err != nil {
					t.Fatal(err)
				}
				c.Algorithms = map[string]Algorithms{endpoint: {HostKeys: tc.hostKeys}}
			})
			status := h.until("a host key or authentication result", func(s Status) bool {
				return s.Phase == PhaseHostKeyPrompt || s.Phase == PhasePasswordPrompt || s.Phase == PhaseFailed
			})
			switch tc.want {
			case "":
				var mismatch *HostKeyAlgorithmError
				if !errors.As(status.Err, &mismatch) || !slices.Equal(mismatch.Wanted, tc.hostKeys) {
					t.Fatalf("wanted a trusted host key conflict for %v, got phase %v, error %v", tc.hostKeys, status.Phase, status.Err)
				}
				return
			default:
				if status.Phase != PhasePasswordPrompt {
					t.Fatalf("expected the saved RSA key to be trusted, got phase %v, error %v", status.Phase, status.Err)
				}
			}
			h.conn.SubmitPassword("pw")
			if got := h.phase(PhaseConnected).Negotiated.HostKey; got != tc.want {
				t.Fatalf("negotiated host key %q, want %q", got, tc.want)
			}
		})
	}
}

// CompatibleWouldAgree decides whether the failure page can offer the
// compatibility retry. It is true only when the peer named an algorithm the
// compatible offer would add; a peer algorithm this build does not implement
// is not freed by a retry.
func TestCompatibleWouldAgree(t *testing.T) {
	mismatch := func(what string, peer ...string) error {
		return fmt.Errorf("ssh: handshake failed: %w", &ssh.AlgorithmNegotiationError{
			What:                what,
			SupportedAlgorithms: []string{"supported-now"},
			RequestedAlgorithms: peer,
		})
	}
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"DSA host key", mismatch("host key", ssh.InsecureKeyAlgoDSA), true},
		{"CBC cipher", mismatch("server to client cipher", ssh.InsecureCipherAES128CBC), true},
		{"SHA-1 MAC", mismatch("client to server MAC", ssh.InsecureHMACSHA196), true},
		{"group1 key exchange", mismatch("key exchange", ssh.InsecureKeyExchangeDH1SHA1), true},
		{"one compatible algorithm among others", mismatch("host key", "unknown-key", ssh.InsecureKeyAlgoDSA), true},
		{"unimplemented UMAC", mismatch("client to server MAC", "umac-64-etm@openssh.com"), false},
		{"compression is not widened", mismatch("client to server compression", "zlib@openssh.com"), false},
		{"unrelated error", errors.New("connection refused"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CompatibleWouldAgree(test.err); got != test.want {
				t.Fatalf("CompatibleWouldAgree = %v, want %v", got, test.want)
			}
		})
	}
}

// A router that can only sign its RSA key as ssh-rsa connects the first time
// because the library offers ssh-rsa last; once the key is saved, the second
// connection must still offer it or the handshake finds nothing in common.
func TestAKnownRSAKeyStillAllowsAServerThatOnlySignsWithSHA1(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(filepath.Join(t.TempDir(), "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.remember("192.168.0.1:22", public); err != nil {
		t.Fatal(err)
	}
	offer, err := hostKeyAlgorithms(keys.algorithms("192.168.0.1:22"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(offer, ssh.KeyAlgoRSA) {
		t.Fatalf("a trusted RSA key leaves out ssh-rsa: %v", offer)
	}
	if offer[0] != ssh.KeyAlgoRSASHA512 {
		t.Fatalf("the SHA-2 variants should stay preferred: %v", offer)
	}
}

// An old device offers only a weak cipher: the defaults cannot reach it, a
// compatible connection can, and says what it agreed on. The AES-CBC key sizes
// are all covered because a device that names only one of them cannot fall back
// to another: a controller that offers just aes256-cbc was unreachable while the
// library implemented only aes128-cbc.
func TestACompatibleConnectionReachesAServerThatOnlyOffersAWeakCipher(t *testing.T) {
	for _, cipher := range []string{ssh.InsecureCipherAES128CBC, ssh.InsecureCipherAES192CBC, ssh.InsecureCipherAES256CBC} {
		t.Run(cipher, func(t *testing.T) {
			legacy := &ssh.Config{Ciphers: []string{cipher}}
			server := startServer(t, func(s *testServer) { s.password = "pw"; s.algorithms = legacy })

			refused := dial(t, server, nil)
			failed := refused.until("the default connection to fail", func(s Status) bool { return s.Phase == PhaseFailed || s.Phase == PhaseHostKeyPrompt })
			if failed.Phase != PhaseFailed {
				t.Fatalf("the defaults negotiated with a cipher they exclude: %+v", failed)
			}

			host, port := server.host()
			allowed := dial(t, server, func(c *Config) {
				c.Algorithms = map[string]Algorithms{EndpointKey(host, port): CompatibleAlgorithms()}
			})
			allowed.phase(PhaseHostKeyPrompt)
			allowed.conn.TrustHostKey(true)
			allowed.phase(PhasePasswordPrompt)
			allowed.conn.SubmitPassword("pw")
			connected := allowed.phase(PhaseConnected)
			if connected.Negotiated.Cipher != cipher {
				t.Fatalf("negotiated %+v", connected.Negotiated)
			}
			if weak := connected.Negotiated.Weak(); !slices.Contains(weak, cipher) {
				t.Fatalf("weak = %v", weak)
			}
			if !strings.Contains(connected.Negotiated.String(), cipher) {
				t.Fatalf("description %q", connected.Negotiated)
			}
		})
	}
}

func TestACustomListLimitsWhatIsOffered(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.password = "pw"
		s.algorithms = &ssh.Config{Ciphers: []string{"aes256-ctr", "aes128-ctr"}}
	})
	host, port := server.host()
	custom, err := ParseAlgorithms("aes128-ctr")
	if err != nil {
		t.Fatal(err)
	}
	h := dial(t, server, func(c *Config) { c.Algorithms = map[string]Algorithms{EndpointKey(host, port): custom} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(true)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("pw")
	connected := h.phase(PhaseConnected)
	if connected.Negotiated.Cipher != "aes128-ctr" || len(connected.Negotiated.Weak()) != 0 {
		t.Fatalf("negotiated %+v", connected.Negotiated)
	}
}

func TestCustomAlgorithmCategoriesDuringHandshake(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.password = "pw"
		// CTR negotiates a separate MAC. Offer two of each so both client
		// preferences are observable in the same handshake.
		s.algorithms = &ssh.Config{
			Ciphers: []string{ssh.CipherAES128CTR, ssh.CipherAES256CTR},
			MACs:    []string{ssh.HMACSHA256, ssh.HMACSHA512},
		}
	})
	host, port := server.host()
	for _, tc := range []struct {
		name, list, wantCipher, wantMAC string
	}{
		{"defaults", "", ssh.CipherAES128CTR, ssh.HMACSHA256},
		{"custom order", "aes256-ctr,aes128-ctr,hmac-sha2-512,hmac-sha2-256", ssh.CipherAES256CTR, ssh.HMACSHA512},
		{"ciphers cleared", "hmac-sha2-512,hmac-sha2-256", ssh.CipherAES128CTR, ssh.HMACSHA512},
		{"MACs cleared", "aes256-ctr,aes128-ctr", ssh.CipherAES256CTR, ssh.HMACSHA256},
		{"only an unavailable cipher selected", "aes192-ctr", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			custom, err := ParseAlgorithms(tc.list)
			if err != nil {
				t.Fatal(err)
			}
			h := dial(t, server, func(c *Config) {
				if tc.list != "" {
					c.Algorithms = map[string]Algorithms{EndpointKey(host, port): custom}
				}
			})
			first := h.until("the algorithm negotiation result", func(s Status) bool {
				return s.Phase == PhaseFailed || s.Phase == PhaseHostKeyPrompt
			})
			if tc.wantCipher == "" {
				var mismatch *ssh.AlgorithmNegotiationError
				if !errors.As(first.Err, &mismatch) || !slices.Equal(mismatch.SupportedAlgorithms, custom.Ciphers) {
					t.Fatalf("expected a cipher mismatch offering only %v, got %v", custom.Ciphers, first.Err)
				}
				return
			}
			if first.Phase != PhaseHostKeyPrompt {
				t.Fatalf("handshake failed: %v", first.Err)
			}
			h.conn.TrustHostKey(false)
			h.phase(PhasePasswordPrompt)
			h.conn.SubmitPassword("pw")
			got := h.phase(PhaseConnected).Negotiated
			if got.Cipher != tc.wantCipher || got.MAC != tc.wantMAC {
				t.Fatalf("negotiated %s / %s, want %s / %s", got.Cipher, got.MAC, tc.wantCipher, tc.wantMAC)
			}
			if tc.list == "" {
				defaults := DefaultAlgorithms()
				firstOffered := func(preferences, offered []string) string {
					for _, name := range preferences {
						if slices.Contains(offered, name) {
							return name
						}
					}
					return ""
				}
				cipher := firstOffered(defaults.Ciphers, server.algorithms.Ciphers)
				mac := firstOffered(defaults.MACs, server.algorithms.MACs)
				if cipher != got.Cipher || mac != got.MAC {
					t.Errorf("displayed defaults prefer %s / %s, negotiated %s / %s", cipher, mac, got.Cipher, got.MAC)
				}
			}
		})
	}
}

// ssh-dss is a weak host key offered only when explicitly asked for (compatible
// or custom) or when a saved DSA key is already on file; the default fallback
// for known hosts must not add it to an unrelated host's offer.
func TestDSAHostKeyIsOfferedOnlyWhenAskedForOrAlreadyKnown(t *testing.T) {
	if slices.Contains(defaultHostKeys(), ssh.InsecureKeyAlgoDSA) {
		t.Fatalf("the default fallback offers ssh-dss: %v", defaultHostKeys())
	}
	if got, err := hostKeyAlgorithms(nil, nil); err != nil || slices.Contains(got, ssh.InsecureKeyAlgoDSA) {
		t.Fatalf("a new host with defaults offers ssh-dss: %v, %v", got, err)
	}
	compatible := CompatibleAlgorithms()
	if !slices.Contains(compatible.HostKeys, ssh.InsecureKeyAlgoDSA) {
		t.Fatal("compatible mode lacks ssh-dss")
	}
	if !slices.Contains(compatible.Weak(), ssh.InsecureKeyAlgoDSA) {
		t.Fatalf("compatible mode does not mark ssh-dss weak: %v", compatible.Weak())
	}
	parsed, err := ParseAlgorithms(ssh.InsecureKeyAlgoDSA)
	if err != nil || !slices.Equal(parsed.HostKeys, []string{ssh.InsecureKeyAlgoDSA}) {
		t.Fatalf("custom list: %+v, %v", parsed, err)
	}
	known := algorithmsFor(ssh.InsecureKeyAlgoDSA)
	if got, err := hostKeyAlgorithms(known, nil); err != nil || len(got) == 0 || got[0] != ssh.InsecureKeyAlgoDSA {
		t.Fatalf("a saved DSA host key is not offered first: %v, %v", got, err)
	}
	for _, known := range [][]string{algorithmsFor(ssh.KeyAlgoRSA), algorithmsFor(ssh.KeyAlgoED25519)} {
		if got, err := hostKeyAlgorithms(known, nil); err != nil || slices.Contains(got, ssh.InsecureKeyAlgoDSA) {
			t.Fatalf("a saved non-DSA host widened its offer with ssh-dss: %v, %v", got, err)
		}
	}
}
