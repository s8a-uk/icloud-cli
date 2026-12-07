package srp

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
)

// Protocol identifies Apple's SRP password derivation variant.
type Protocol string

const (
	ProtocolS2K   Protocol = "s2k"
	ProtocolS2KFO Protocol = "s2k_fo"
)

// RFC 5054 Appendix A.3 2048-bit safe prime N and generator g = 2.
const rfc5054N2048Hex = "" +
	"AC6BDB41324A9A9BF166DE5E1389582FAF72B6651987EE07FC319294" +
	"3DB56050A37329CBB4A099ED8193E0757767A13DD52312AB4B03310D" +
	"CD7F48A9DA04FD50E8083969EDB767B0CF6095179A163AB3661A05FB" +
	"D5FAAAE82918A9962F0B93B855F97993EC975EEAA80D740ADBF4FF74" +
	"7359D041D5C33EA71D281E446B14773BCA97B43A23FB801676BD207A" +
	"436C6481F1D2B9078717461A5B9D32E688F87748544523B524B0D57D" +
	"5EA77A2775D2ECFA032CFBDBF52FB3786160279004E57AE6AF874E73" +
	"03CE53299CCC041C7BC308D82A5698F3A8D0C38271AE35F8E9DBFBB6" +
	"94B5C803D89F7AE435DE236D525F54759B65E372FCD68EF20FA7111F" +
	"9E4AFF73"

var (
	groupN *big.Int
	groupG = big.NewInt(2)
	nLen   int
)

func init() {
	var ok bool
	groupN, ok = new(big.Int).SetString(rfc5054N2048Hex, 16)
	if !ok {
		panic("srp: invalid RFC 5054 N constant")
	}
	nLen = len(groupN.Bytes())
}

// Client implements Apple's SRP-6a client (RFC 5054 NG_2048, SHA-256, no username in x).
type Client struct {
	username string
	a        *big.Int
	A        *big.Int
	sessionK []byte
	m1       []byte
	m2       []byte
}

// NewClient generates a fresh ephemeral secret a and public key A = g^a mod N.
func NewClient(username string) (*Client, error) {
	aBytes := make([]byte, 32)
	if _, err := rand.Read(aBytes); err != nil {
		return nil, fmt.Errorf("srp: generate ephemeral key: %w", err)
	}
	return newClientWithSecret(username, new(big.Int).SetBytes(aBytes)), nil
}

// newClientWithSecret is deterministic for unit tests.
func newClientWithSecret(username string, a *big.Int) *Client {
	A := new(big.Int).Exp(groupG, a, groupN)
	return &Client{
		username: username,
		a:        a,
		A:        A,
	}
}

// PublicA returns the big-endian bytes of A.
func (c *Client) PublicA() []byte {
	return c.A.Bytes()
}

// EncodePassword derives the Apple SRP password key via PBKDF2-HMAC-SHA256.
func EncodePassword(password string, salt []byte, iterations int, protocol Protocol) ([]byte, error) {
	if iterations <= 0 {
		return nil, errors.New("srp: iterations must be positive")
	}
	pwHash := sha256.Sum256([]byte(password))
	var digest []byte
	switch protocol {
	case ProtocolS2K:
		digest = pwHash[:]
	case ProtocolS2KFO:
		hexStr := fmt.Sprintf("%x", pwHash[:])
		digest = []byte(hexStr)
	default:
		return nil, fmt.Errorf("srp: unsupported protocol %q", protocol)
	}
	key, err := pbkdf2.Key(sha256.New, string(digest), salt, iterations, 32)
	if err != nil {
		return nil, fmt.Errorf("srp: pbkdf2: %w", err)
	}
	return key, nil
}

// ProcessChallenge computes client proof M1, expected server proof M2, and session key K.
func (c *Client) ProcessChallenge(password string, salt, serverB []byte, iterations int, protocol Protocol) (m1 []byte, m2 []byte, err error) {
	B := new(big.Int).SetBytes(serverB)
	if new(big.Int).Mod(B, groupN).Sign() == 0 {
		return nil, nil, errors.New("srp: invalid server public key B (B mod N == 0)")
	}

	derivedKey, err := EncodePassword(password, salt, iterations, protocol)
	if err != nil {
		return nil, nil, err
	}

	// k = H(N || PAD(g))
	k := hashBigInt(pad(groupN), pad(groupG))

	// u = H(PAD(A) || PAD(B))
	u := hashBigInt(pad(c.A), pad(B))
	if u.Sign() == 0 {
		return nil, nil, errors.New("srp: invalid scrambling parameter u == 0")
	}

	// Apple SRP (no_username_in_x): x = H(salt || H(":" || derivedKey))
	innerH := sha256.New()
	innerH.Write([]byte(":"))
	innerH.Write(derivedKey)
	x := hashBigInt(salt, innerH.Sum(nil))

	// S = (B - k * g^x)^(a + u * x) mod N
	gx := new(big.Int).Exp(groupG, x, groupN)
	kgx := new(big.Int).Mul(k, gx)
	kgx.Mod(kgx, groupN)

	base := new(big.Int).Sub(B, kgx)
	base.Mod(base, groupN)

	exp := new(big.Int).Mul(u, x)
	exp.Add(exp, c.a)

	S := new(big.Int).Exp(base, exp, groupN)

	// K = H(S)
	kSum := sha256.Sum256(S.Bytes())
	c.sessionK = kSum[:]

	// M1 = H((H(N) XOR H(PAD(g))) || H(I) || s || A || B || K)
	// Under RFC 5054 compatibility (pysrp rfc5054_enable), g is padded to len(N) bytes in H(N) XOR H(g).
	hN := sha256.Sum256(groupN.Bytes())
	hG := sha256.Sum256(pad(groupG))
	var hNG [sha256.Size]byte
	for i := range hNG {
		hNG[i] = hN[i] ^ hG[i]
	}
	hI := sha256.Sum256([]byte(c.username))

	m1H := sha256.New()
	m1H.Write(hNG[:])
	m1H.Write(hI[:])
	m1H.Write(salt)
	m1H.Write(c.A.Bytes())
	m1H.Write(B.Bytes())
	m1H.Write(c.sessionK)
	c.m1 = m1H.Sum(nil)

	// M2 = H(A || M1 || K)
	m2H := sha256.New()
	m2H.Write(c.A.Bytes())
	m2H.Write(c.m1)
	m2H.Write(c.sessionK)
	c.m2 = m2H.Sum(nil)

	return bytes.Clone(c.m1), bytes.Clone(c.m2), nil
}

// VerifyServer checks the server-returned M2 proof in constant time.
func (c *Client) VerifyServer(serverM2 []byte) error {
	if len(c.m2) == 0 {
		return errors.New("srp: challenge not processed yet")
	}
	if subtle.ConstantTimeCompare(c.m2, serverM2) != 1 {
		return errors.New("srp: server proof M2 mismatch")
	}
	return nil
}

func pad(v *big.Int) []byte {
	b := v.Bytes()
	if len(b) >= nLen {
		return b
	}
	out := make([]byte, nLen)
	copy(out[nLen-len(b):], b)
	return out
}

func hashBigInt(parts ...[]byte) *big.Int {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return new(big.Int).SetBytes(h.Sum(nil))
}
