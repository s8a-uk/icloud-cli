package srp

import (
	"bytes"
	"crypto/sha256"
	"math/big"
	"testing"
)

func TestEncodePasswordVariants(t *testing.T) {
	salt := []byte("0123456789abcdef")
	k1, err := EncodePassword("correct-horse", salt, 1000, ProtocolS2K)
	if err != nil {
		t.Fatalf("s2k error: %v", err)
	}
	k2, err := EncodePassword("correct-horse", salt, 1000, ProtocolS2KFO)
	if err != nil {
		t.Fatalf("s2k_fo error: %v", err)
	}
	if len(k1) != 32 || len(k2) != 32 {
		t.Fatalf("expected 32-byte keys, got %d and %d", len(k1), len(k2))
	}
	if bytes.Equal(k1, k2) {
		t.Fatal("s2k and s2k_fo must produce distinct keys")
	}
	if _, err := EncodePassword("pw", salt, 1000, Protocol("unknown")); err == nil {
		t.Fatal("expected error for unsupported protocol")
	}
}

func TestSRPRoundTrip(t *testing.T) {
	username := "alice@example.com"
	password := "s3cr3t-password"
	salt := []byte("16bytes-of-salt!")
	iterations := 1000

	for _, proto := range []Protocol{ProtocolS2K, ProtocolS2KFO} {
		t.Run(string(proto), func(t *testing.T) {
			client := newClientWithSecret(username, big.NewInt(123456789))
			A := new(big.Int).SetBytes(client.PublicA())

			// Simulate SRP server verifier v = g^x mod N
			derived, err := EncodePassword(password, salt, iterations, proto)
			if err != nil {
				t.Fatalf("EncodePassword: %v", err)
			}
			inner := sha256.New()
			inner.Write([]byte(":"))
			inner.Write(derived)
			x := hashBigInt(salt, inner.Sum(nil))
			v := new(big.Int).Exp(groupG, x, groupN)

			k := hashBigInt(pad(groupN), pad(groupG))
			b := big.NewInt(987654321)
			// B = (k*v + g^b) mod N
			kv := new(big.Int).Mul(k, v)
			gb := new(big.Int).Exp(groupG, b, groupN)
			B := new(big.Int).Add(kv, gb)
			B.Mod(B, groupN)

			m1, m2, err := client.ProcessChallenge(password, salt, B.Bytes(), iterations, proto)
			if err != nil {
				t.Fatalf("ProcessChallenge: %v", err)
			}

			// Server computes S = (A * v^u)^b mod N
			u := hashBigInt(pad(A), pad(B))
			vu := new(big.Int).Exp(v, u, groupN)
			Avu := new(big.Int).Mul(A, vu)
			Avu.Mod(Avu, groupN)
			S := new(big.Int).Exp(Avu, b, groupN)
			K := sha256.Sum256(S.Bytes())

			// Server verifies M1 and computes M2 (RFC 5054: H(PAD(g)))
			hN := sha256.Sum256(groupN.Bytes())
			hG := sha256.Sum256(pad(groupG))
			var hNG [sha256.Size]byte
			for i := range hNG {
				hNG[i] = hN[i] ^ hG[i]
			}
			hI := sha256.Sum256([]byte(username))
			expM1H := sha256.New()
			expM1H.Write(hNG[:])
			expM1H.Write(hI[:])
			expM1H.Write(salt)
			expM1H.Write(A.Bytes())
			expM1H.Write(B.Bytes())
			expM1H.Write(K[:])
			expM1 := expM1H.Sum(nil)

			if !bytes.Equal(m1, expM1) {
				t.Fatalf("M1 mismatch")
			}

			expM2H := sha256.New()
			expM2H.Write(A.Bytes())
			expM2H.Write(expM1)
			expM2H.Write(K[:])
			expM2 := expM2H.Sum(nil)

			if !bytes.Equal(m2, expM2) {
				t.Fatalf("M2 mismatch")
			}
			if err := client.VerifyServer(expM2); err != nil {
				t.Fatalf("VerifyServer failed: %v", err)
			}
			badM2 := bytes.Clone(expM2)
			badM2[0] ^= 0xff
			if err := client.VerifyServer(badM2); err == nil {
				t.Fatal("expected VerifyServer to fail on bad M2")
			}
		})
	}
}

func TestSRPRejectsZeroB(t *testing.T) {
	c := newClientWithSecret("user@example.com", big.NewInt(42))
	if _, _, err := c.ProcessChallenge("pw", []byte("salt"), groupN.Bytes(), 1000, ProtocolS2K); err == nil {
		t.Fatal("expected error when B mod N == 0")
	}
}
