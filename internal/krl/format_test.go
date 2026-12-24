package krl

import (
	"encoding/base64"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestHandmadeFiles asks ssh-keygen about sections that it reads and does not write.
func TestHandmadeFiles(t *testing.T) {
	w := newWorkshop(t)
	w.key("ca", "ed25519", 0)
	w.key("host", "ed25519", 0)
	w.key("small", "rsa", 1024)
	w.cert("host1", "ca", "host", "one", 1)
	w.cert("host5", "ca", "host", "five", 5)
	w.cert("hostmax", "ca", "host", "max", math.MaxUint64)
	files := []string{"host.pub", "ca.pub", "host1-cert.pub", "host5-cert.pub", "hostmax-cert.pub"}

	ca := string(w.public("ca.pub").Marshal())
	host := string(w.public("host.pub").Marshal())
	cert := string(w.public("host5-cert.pub").Marshal())
	forged := []byte(cert)
	forged[len(forged)-1] ^= 1
	of := func(ca string, sections ...string) []byte {
		return file(sect(sectionCertificates, str(ca)+str("reserved")+strings.Join(sections, "")))
	}
	extension := func(critical string) string { return str("name@example.com") + critical + str("contents") }
	five, one, last := "host5-cert.pub", "host1-cert.pub", "hostmax-cert.pub"
	longest := strings.Repeat("\xff", maxBitmap)

	for _, c := range []struct {
		name    string
		krl     []byte
		ok      bool
		revoked []string
	}{
		{"no section", file(), true, nil},
		{"unknown version", []byte(magic + u32(2) + u64(0) + u64(0) + u64(0) + str() + str()), false, nil},
		{"zero byte in the comment", []byte(magic + u32(1) + u64(0) + u64(0) + u64(0) + str() + str("a\x00b")), false, nil},
		{"unknown section", file(sect(9)), false, nil},

		{"extension", file(sect(sectionExtension, extension("\x00")), sect(sectionExplicitKey, str(host))), true,
			[]string{"host.pub", one, five, last}},
		{"critical extension", file(sect(sectionExtension, extension("\x01"))), false, nil},
		{"critical extension of another value", file(sect(sectionExtension, extension("\x02"))), false, nil},
		{"data after an extension", file(sect(sectionExtension, extension("\x00")+"x")), false, nil},
		{"extension with no contents", file(sect(sectionExtension, str("name")+"\x00")), false, nil},
		{"extension with no flag", file(sect(sectionExtension, str("name"))), false, nil},
		{"extension with no name", file(sect(sectionExtension, "x")), false, nil},
		{"certificate extension", of(ca, sect(certExtension, extension("\x00")), sect(certSerialList, u64(5))), true,
			[]string{five}},
		{"critical certificate extension", of(ca, sect(certExtension, extension("\x01"))), false, nil},
		{"data after a certificate extension", of(ca, sect(certExtension, extension("\x00")+"x")), false, nil},

		{"signature", file(sect(sectionExplicitKey, str(ca)), sect(sectionSignature, ca)+str("signature")), true,
			[]string{"ca.pub", one, five, last}},
		{"section after a signature", file(sect(sectionSignature, ca)+str("signature"), sect(sectionExplicitKey, str(ca))),
			true, []string{"ca.pub", one, five, last}},
		{"signature with no second string", file(sect(sectionSignature, ca)), false, nil},

		{"no CA key and no reserved field", file(sect(sectionCertificates)), false, nil},
		{"no reserved field", file(sect(sectionCertificates, str(ca))), false, nil},
		{"empty certificate section", of(ca), true, nil},
		{"bad CA key", of("key", sect(certSerialList, u64(5))), false, nil},
		{"data after the CA key", of(ca+"x", sect(certSerialList, u64(5))), false, nil},
		{"RSA CA key", of(string(w.public("small.pub").Marshal()), sect(certSerialList, u64(5))), true, nil},
		{"certificate as the CA key", of(cert, sect(certSerialList, u64(5))), true, nil},
		{"forged certificate as the CA key", of(string(forged), sect(certSerialList, u64(5))), false, nil},
		{"unknown certificate section", of(ca, sect(0x24)), false, nil},
		{"cut certificate section", of(ca, "\x20"), false, nil},

		{"serial list", of(ca, sect(certSerialList, u64(5)+u64(1)+u64(5))), true, []string{one, five}},
		{"empty serial list", of(ca, sect(certSerialList)), true, nil},
		{"serial zero", of(ca, sect(certSerialList, u64(0))), false, nil},
		{"cut serial", of(ca, sect(certSerialList, "1234567")), false, nil},
		{"one CA in two sections", file(
			sect(sectionCertificates, str(ca)+str()+sect(certSerialList, u64(5))),
			sect(sectionCertificates, str(ca)+str()+sect(certSerialList, u64(1)))), true, []string{one, five}},

		{"spans that overlap", of(ca, sect(certSerialRange, u64(4)+u64(9)), sect(certSerialRange, u64(2)+u64(6)),
			sect(certSerialRange, u64(3)+u64(3))), true, []string{five}},
		{"spans to the last serial", of("", sect(certSerialRange, u64(7)+u64(math.MaxUint64)),
			sect(certSerialList, u64(math.MaxUint64)+u64(1))), true, []string{one, last}},
		{"range from zero", of(ca, sect(certSerialRange, u64(0)+u64(9))), false, nil},
		{"range that goes back", of(ca, sect(certSerialRange, u64(9)+u64(4))), false, nil},
		{"range with no end", of(ca, sect(certSerialRange, u64(9))), false, nil},
		{"empty range", of(ca, sect(certSerialRange)), false, nil},
		{"data after a range", of(ca, sect(certSerialRange, u64(4)+u64(9)+"x")), false, nil},

		{"bitmap", of(ca, sect(certSerialBitmap, u64(1)+str("\x11"))), true, []string{one, five}},
		{"bitmap of zeros", of(ca, sect(certSerialBitmap, u64(1)+str("\x00\x00"))), true, nil},
		{"empty bitmap", of(ca, sect(certSerialBitmap, u64(0)+str())), true, nil},
		{"bitmap from zero", of(ca, sect(certSerialBitmap, u64(0)+str("\x20"))), true, []string{five}},
		{"bitmap with the serial zero", of(ca, sect(certSerialBitmap, u64(0)+str("\x21"))), false, nil},
		{"bitmap to the last serial", of(ca, sect(certSerialBitmap, u64(math.MaxUint64-9)+str("\x02\x01"))), true,
			[]string{last}},
		{"bitmap past the last serial", of(ca, sect(certSerialBitmap, u64(math.MaxUint64-8)+str("\x02\x01"))), false, nil},
		{"negative bitmap", of(ca, sect(certSerialBitmap, u64(1)+str("\x80"))), false, nil},
		{"longest bitmap", of(ca, sect(certSerialBitmap, u64(2)+str("\x00"+longest))), true, []string{five}},
		{"bitmap that is too long", of(ca, sect(certSerialBitmap, u64(2)+str("\x01"+longest))), false, nil},
		{"long bitmap of zeros", of(ca, sect(certSerialBitmap, u64(2)+str("\x00\x00"+longest))), false, nil},
		{"bitmap with no bits", of(ca, sect(certSerialBitmap, u64(2))), false, nil},
		{"bitmap with no start", of(ca, sect(certSerialBitmap)), false, nil},
		{"data after a bitmap", of(ca, sect(certSerialBitmap, u64(2)+str("\x01")+"x")), false, nil},

		{"id with a zero byte at its end", of(ca, sect(certKeyID, str("five\x00")+str("one"))), true, []string{one, five}},
		{"id with a zero byte inside", of(ca, sect(certKeyID, str("five\x00\x00"))), false, nil},
		{"cut id", of(ca, sect(certKeyID, u32(9)+"five")), false, nil},

		{"certificate as a key", file(sect(sectionExplicitKey, str(cert))), true, nil},
		{"key that is no key", file(sect(sectionExplicitKey, str("x")+str())), true, nil},
		{"cut key", file(sect(sectionExplicitKey, u32(9)+"x")), false, nil},
		{"short SHA1 hash", file(sect(sectionSHA1, str("x"))), false, nil},
		{"short SHA256 hash", file(sect(sectionSHA256, str(strings.Repeat("x", 20)))), false, nil},
		{"longest length", file("\x02\xff\xff\xff\xff"), false, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := &workshop{t: t, dir: w.dir}
			revoked, ok := w.compare(c.krl, files)
			require.Equal(t, c.ok, ok)
			require.ElementsMatch(t, c.revoked, revoked)
		})
	}
}

func TestText(t *testing.T) {
	w := newWorkshop(t)
	w.key("ca", "ed25519", 0)
	w.key("host", "rsa", 2048)
	w.key("free", "ecdsa", 521)
	w.key("small", "rsa", 1024)
	w.cert("host5", "ca", "host", "five", 5)
	w.cert("free6", "ca", "free", "six", 6)
	files := []string{"ca.pub", "host.pub", "free.pub", "host5-cert.pub", "free6-cert.pub"}
	line := func(name string) string { return string(w.read(name)) }
	host, cert := line("host.pub"), line("host5-cert.pub")
	_, rest, _ := strings.Cut(host, " ")
	blob, _, _ := strings.Cut(rest, " ")
	// An RSA key with a modulus of few bits, which ssh-keygen does not make.
	small := base64.StdEncoding.EncodeToString([]byte(str("ssh-rsa") + str("\x03") + str("\x01\x01")))
	forged := w.public("host5-cert.pub").Marshal()
	forged[len(forged)-1] ^= 1
	ofHost := []string{"host.pub", "host5-cert.pub"}

	for _, c := range []struct {
		name, text string
		ok         bool
		revoked    []string
	}{
		{"empty", "", true, nil},
		{"comments and empty lines", "# a comment\n\n \t \n\t# " + host, true, nil},
		{"key", host, true, ofHost},
		{"key after others", "# keys\n\n" + line("small.pub") + " \t" + host, true, ofHost},
		{"key with no comment", "ssh-rsa \t " + blob, true, ofHost},
		{"end of a line of Windows", "ssh-rsa " + blob + "\r\n" + strings.TrimSpace(line("free.pub")) + "\r\n", true,
			append([]string{"free.pub", "free6-cert.pub"}, ofHost...)},
		{"key under a name of its signatures", "rsa-sha2-256 " + blob + "\n", true, ofHost},
		{"key of a CA", line("ca.pub"), true, []string{"ca.pub", "host5-cert.pub", "free6-cert.pub"}},
		{"certificate", cert, true, ofHost},
		{"RSA key that is too small", "ssh-rsa " + small + "\n" + host, true, ofHost},
		{"line cut by a zero byte", "ssh-rsa " + blob + " \x00junk\n", true, ofHost},

		{"forged certificate", "ssh-rsa-cert-v01@openssh.com " + base64.StdEncoding.EncodeToString(forged), false, nil},
		{"unknown type", "ssh-none " + blob, false, nil},
		{"other type", "ssh-ed25519 " + blob, false, nil},
		{"type alone", host + "ssh-rsa\n", false, nil},
		{"no key", "ssh-rsa \n", false, nil},
		{"bad base64", "ssh-rsa ????\n", false, nil},
		{"options before the key", "no-pty " + host, false, nil},
		{"part of the magic", magic[:6], false, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			list, err := Parse([]byte(c.text))
			if !c.ok {
				require.Error(t, err)
				require.Nil(t, list)
				return
			}
			require.NoError(t, err)
			var revoked []string
			for _, name := range files {
				if list.Revoked(w.public(name)) {
					revoked = append(revoked, name)
				}
			}
			require.ElementsMatch(t, c.revoked, revoked)
		})
	}
}
