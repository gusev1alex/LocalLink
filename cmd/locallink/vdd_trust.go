package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	vddInfSHA    = "2cb2bbf71a3174bc37e5e12be245eb8b767b6b3aac0ab2b36da55ccc61f943b9"
	vddDLLSHA    = "b0e39e6ea01171f1dca7b047d09100400f40883ce6a4fe1b37eb80ac095d7828"
	vddSignerSHA = "69dfd3e1cbd49f039463edfe4c0d876c1dc7fdcd3aef08700a41355dc6c15fdb"
	vddPublisher = "SignPath Foundation"
	// The PE catalog tag is the Authenticode digest, distinct from the raw file hash.
	vddDLLTag = "A43BD31DAE0ADB8353BDA999FD6F6D2F9C6D9C8C2919C1D9437121282ABE667A"
)

// SetupVerifyInfFile can return FALSE for a valid non-WHQL Authenticode
// signature. These two statuses are meaningful only after independent
// verification of this exact release, its signer, chain and both members.
// https://learn.microsoft.com/windows-hardware/drivers/install/using-setupapi-to-verify-driver-authenticode-signatures
func acceptVDDSigner(ok bool, code uint32, signer string, verifiedPackage bool) bool {
	if !verifiedPackage || !strings.EqualFold(signer, vddPublisher) {
		return false
	}
	return ok || code == 0xe0000241 || code == 0xe0000242
}

func checkVDDBytes(data []byte, expected string) error {
	hash := sha256.Sum256(data)
	if hex.EncodeToString(hash[:]) != expected {
		return errors.New("SHA-256 не совпадает с пакетом VDD 26.12.3 x64")
	}
	return nil
}

// Identify the one primary PKCS#7 signer by issuer and serial, never by
// certificate order or a timestamp countersigner. This checks identity only.
// WinVerifyTrust is separately required for signature and chain validation.
func checkVDDPublisher(cat []byte) error {
	invalid := errors.New("не удалось подтвердить сертификат SignPath Foundation в MttVDD.cat")
	var content struct {
		Type asn1.ObjectIdentifier
		Data asn1.RawValue `asn1:"tag:0"`
	}
	if rest, err := asn1.Unmarshal(cat, &content); err != nil || len(rest) != 0 || content.Type.String() != "1.2.840.113549.1.7.2" {
		return invalid
	}
	var signed struct {
		Version      int
		Algorithms   asn1.RawValue
		Content      asn1.RawValue
		Certificates asn1.RawValue `asn1:"tag:0"`
		Signers      []struct {
			Version int
			ID      struct {
				Issuer asn1.RawValue
				Serial *big.Int
			}
		} `asn1:"set"`
	}
	if rest, err := asn1.Unmarshal(content.Data.Bytes, &signed); err != nil || len(rest) != 0 || len(signed.Signers) != 1 {
		return invalid
	}
	id := signed.Signers[0].ID
	certs, err := x509.ParseCertificates(signed.Certificates.Bytes)
	if err != nil {
		return fmt.Errorf("%w: %v", invalid, err)
	}
	for _, cert := range certs {
		if id.Serial == nil || cert.SerialNumber.Cmp(id.Serial) != 0 || !bytes.Equal(cert.RawIssuer, id.Issuer.FullBytes) {
			continue
		}
		if checkVDDBytes(cert.Raw, vddSignerSHA) != nil || cert.Subject.CommonName != vddPublisher || len(cert.Subject.Organization) != 1 || cert.Subject.Organization[0] != vddPublisher {
			return invalid
		}
		for _, usage := range cert.ExtKeyUsage {
			if usage == x509.ExtKeyUsageCodeSigning {
				return nil
			}
		}
	}
	return invalid
}
