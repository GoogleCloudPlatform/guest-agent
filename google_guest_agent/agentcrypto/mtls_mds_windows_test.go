// Copyright 2026 Google LLC

// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at

//     https://www.apache.org/licenses/LICENSE-2.0

// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package agentcrypto

import (
	"bytes"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

func TestGeneratePFX(t *testing.T) {
	key, keyPEM := generatePrivateKey(t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: "test",
		},
		NotBefore: time.Now(),
		NotAfter:  time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("x509.CreateCertificate() failed: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	pfx, err := generatePFX(append(certPEM, keyPEM...))
	if err != nil {
		t.Fatalf("generatePFX() failed: %v", err)
	}

	gotKey, gotCert, err := pkcs12.Decode(pfx, "")
	if err != nil {
		t.Fatalf("pkcs12.Decode(generatePFX()) failed: %v", err)
	}
	if !bytes.Equal(gotCert.Raw, der) {
		t.Errorf("pkcs12.Decode(generatePFX()) returned a different certificate than the input")
	}
	if !key.Equal(gotKey) {
		t.Errorf("pkcs12.Decode(generatePFX()) returned a different private key than the input")
	}
}

func TestGeneratePFXError(t *testing.T) {
	_, keyPEM := generatePrivateKey(t)

	tests := []struct {
		name  string
		creds []byte
	}{
		{
			name:  "empty",
			creds: nil,
		},
		{
			name:  "no_pem_block",
			creds: []byte("not a PEM block"),
		},
		{
			name:  "key_instead_of_certificate",
			creds: keyPEM,
		},
		{
			name:  "missing_key",
			creds: []byte(validCertPEM),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := generatePFX(tc.creds); err == nil {
				t.Errorf("generatePFX(%q) succeeded, want error", tc.creds)
			}
		})
	}
}
