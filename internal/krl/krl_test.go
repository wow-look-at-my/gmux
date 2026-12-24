package krl

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// subjects makes the keys and the certificates that each KRL of ssh-keygen is asked about.
func subjects(t *testing.T) (*workshop, []string) {
	w := newWorkshop(t)
	w.key("ca", "ed25519", 0)
	w.key("other", "ecdsa", 256)
	w.key("ed", "ed25519", 0)
	w.key("rsa", "rsa", 2048)
	w.key("ec", "ecdsa", 384)
	sk := "sk-ssh-ed25519@openssh.com"
	key, err := ssh.ParsePublicKey([]byte(str(sk) + str(strings.Repeat("k", 32)) + str("ssh:")))
	require.NoError(t, err)
	w.write("sk.pub", fmt.Appendf(nil, "%s sk\n", strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))))

	w.cert("ed0", "ca", "ed", "zero", 0)
	w.cert("ed5", "ca", "ed", "five", 5)
	w.cert("rsa9", "ca", "rsa", "nine", 9)
	w.cert("rsa10", "ca", "rsa", "ten", 10)
	w.cert("ec15", "ca", "ec", "fifteen", 15)
	w.cert("ec20", "ca", "ec", "twenty", 20)
	w.cert("sk21", "ca", "sk", "twenty one", 21)
	w.cert("edmax", "ca", "ed", "max", math.MaxUint64)
	w.cert("other5", "other", "ed", "five", 5)
	w.cert("other15", "other", "rsa", "x", 15)
	return w, []string{
		"ca.pub", "other.pub", "ed.pub", "rsa.pub", "ec.pub", "sk.pub",
		"ed0-cert.pub", "ed5-cert.pub", "rsa9-cert.pub", "rsa10-cert.pub", "ec15-cert.pub",
		"ec20-cert.pub", "sk21-cert.pub", "edmax-cert.pub", "other5-cert.pub", "other15-cert.pub",
	}
}

func TestAgreesWithSSHKeygen(t *testing.T) {
	w, all := subjects(t)
	line := func(name string) string { return string(w.read(name)) }
	fingerprint := func(name string) string { return ssh.FingerprintSHA256(w.public(name)) }
	ofEd := []string{"ed.pub", "ed0-cert.pub", "ed5-cert.pub", "edmax-cert.pub", "other5-cert.pub"}
	ofRSA := []string{"rsa.pub", "rsa9-cert.pub", "rsa10-cert.pub", "other15-cert.pub"}
	ofEC := []string{"ec.pub", "ec15-cert.pub", "ec20-cert.pub"}
	ofSK := []string{"sk.pub", "sk21-cert.pub"}
	ofOther := []string{"other.pub", "other5-cert.pub", "other15-cert.pub"}

	for _, c := range []struct {
		name, ca, spec string
		revoked        []string
	}{
		{"empty", "", "", nil},
		{"empty with a CA", "ca.pub", "", nil},
		{"serial", "ca.pub", "serial: 5\n", []string{"ed5-cert.pub"}},
		{"serial of another CA", "other.pub", "serial: 5\n", []string{"other5-cert.pub"}},
		{"serial of every CA", "none", "serial: 5\n", []string{"ed5-cert.pub", "other5-cert.pub"}},
		{"last serial", "ca.pub", "serial: 18446744073709551615\n", []string{"edmax-cert.pub"}},
		{"range", "ca.pub", "serial: 10-20\n", []string{"rsa10-cert.pub", "ec15-cert.pub", "ec20-cert.pub"}},
		{"range of every CA", "none", "serial: 10-20\n",
			[]string{"rsa10-cert.pub", "ec15-cert.pub", "ec20-cert.pub", "other15-cert.pub"}},
		{"range to the last serial", "ca.pub", "serial: 21-18446744073709551615\n",
			[]string{"sk21-cert.pub", "edmax-cert.pub"}},
		{"serials in several spans", "ca.pub", "serial: 9\nserial: 1000\nserial: 15-16\nserial: 100000-200000\n",
			[]string{"rsa9-cert.pub", "ec15-cert.pub"}},
		{"id", "ca.pub", "id: five\nid: twenty one\nid: absent\n", []string{"ed5-cert.pub", "sk21-cert.pub"}},
		{"id with the serial zero", "ca.pub", "id: zero\n", []string{"ed0-cert.pub"}},
		{"id of every CA", "none", "id: five\n", []string{"ed5-cert.pub", "other5-cert.pub"}},
		{"key", "", "key: " + line("ed.pub"), ofEd},
		{"key of a certificate", "", "key: " + line("ec15-cert.pub"), ofEC},
		{"security key", "", "key: " + line("sk.pub"), ofSK},
		{"key of a CA", "", "key: " + line("other.pub"), ofOther},
		{"sha1", "", "sha1: " + line("rsa.pub"), ofRSA},
		{"sha1 of a CA", "", "sha1: " + line("other.pub"), ofOther},
		{"sha1 of a certificate", "", "sha1: " + line("sk21-cert.pub"), ofSK},
		{"sha256", "", "sha256: " + line("ec.pub"), ofEC},
		{"sha256 of a CA", "", "sha256: " + line("other.pub"), ofOther},
		{"hash", "", "hash: " + fingerprint("rsa.pub") + "\n", ofRSA},
		{"plain key", "", line("ed.pub"), ofEd},
		{"certificate", "", line("ec15-cert.pub"), []string{"ec15-cert.pub"}},
		{"certificate with the serial zero", "", line("ed0-cert.pub"), []string{"ed0-cert.pub"}},
		{"every kind", "ca.pub", "serial: 9\nserial: 20-21\nid: max\nkey: " + line("other.pub") + "sha1: " +
			line("ec.pub") + "sha256: " + line("sk.pub"),
			append([]string{"ec.pub", "sk.pub", "rsa9-cert.pub", "ec15-cert.pub", "ec20-cert.pub",
				"sk21-cert.pub", "edmax-cert.pub"}, ofOther...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The subtest has its own t, so a failure stops it alone.
			w := &workshop{t: t, dir: w.dir}
			revoked, ok := w.compare(w.krl(c.ca, c.spec), all)
			require.True(t, ok)
			require.ElementsMatch(t, c.revoked, revoked)
		})
	}
}

// subsections returns the types of the sections inside the certificate sections of a KRL.
func subsections(t *testing.T, krl []byte) map[uint8]int {
	b := buffer(krl[len(magic):])
	require.NoError(t, parseHeader(&b))
	kinds := map[uint8]int{}
	for len(b) > 0 {
		kind, body, err := section(&b)
		require.NoError(t, err)
		if kind != sectionCertificates {
			continue
		}
		for range 2 {
			_, err := body.str()
			require.NoError(t, err)
		}
		for len(body) > 0 {
			kind, _, err := section(&body)
			require.NoError(t, err)
			kinds[kind]++
		}
	}
	return kinds
}

func TestSerialSections(t *testing.T) {
	w := newWorkshop(t)
	w.key("ca", "ed25519", 0)
	w.key("host", "ed25519", 0)
	const first, count = 95, 60
	var files []string
	args := []string{"-q", "-s", "ca", "-I", "id", "-n", "host", "-h", "-z", fmt.Sprintf("+%d", first)}
	for n := range count {
		name := fmt.Sprintf("s%d", first+n)
		w.write(name+".pub", w.read("host.pub"))
		args = append(args, name+".pub")
		files = append(files, name+"-cert.pub")
	}
	w.keygen(args...)

	var adjacent, sparse strings.Builder
	var inAdjacent, inSparse []string
	for n := range count {
		serial := first + n
		if serial >= 100 && serial < 150 && serial%7 != 0 && serial%11 != 0 {
			fmt.Fprintf(&adjacent, "serial: %d\n", serial)
			inAdjacent = append(inAdjacent, files[n])
		}
		if serial == 97 || serial == 140 {
			inSparse = append(inSparse, files[n])
		}
	}
	for _, serial := range []uint64{97, 140, 1 << 20, 1 << 40, 1 << 63} {
		fmt.Fprintf(&sparse, "serial: %d\n", serial)
	}

	for _, c := range []struct {
		name, spec string
		section    uint8
		revoked    []string
	}{
		{"bitmap", adjacent.String(), certSerialBitmap, inAdjacent},
		{"list", sparse.String(), certSerialList, inSparse},
		{"range", "serial: 95-1000000\n", certSerialRange, files},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := &workshop{t: t, dir: w.dir}
			krl := w.krl("ca.pub", c.spec)
			require.NotZero(t, subsections(t, krl)[c.section], "the KRL has the section that the test is for")
			revoked, ok := w.compare(krl, files)
			require.True(t, ok)
			require.ElementsMatch(t, c.revoked, revoked)
		})
	}
}

// TestCutFile gives Parse the start of a file at each length.
func TestCutFile(t *testing.T) {
	w := newWorkshop(t)
	w.key("ca", "ed25519", 0)
	w.key("host", "ed25519", 0)
	w.key("gone", "ed25519", 0)
	w.cert("host5", "ca", "host", "five", 5)
	files := []string{"host.pub", "gone.pub", "host5-cert.pub"}
	gone := string(w.read("gone.pub"))
	spec := "serial: 5\nserial: 100-90000\nid: five\nkey: " + gone + "sha1: " + gone + "sha256: " + gone
	for n := range 40 {
		spec += fmt.Sprintf("serial: %d\n", 200000+3*n)
	}
	krl := w.krl("ca.pub", spec)

	lists := 0
	for n := range len(krl) + 1 {
		if n >= len(magic) {
			if _, ok := w.compare(krl[:n:n], files); ok {
				lists++
			}
			continue
		}
		// With part of the magic the file is a text.
		_, err := Parse(krl[:n:n])
		require.Equal(t, n == 0, err == nil, "length %d", n)
	}
	// The end of the header and the end of each of the sections.
	require.Equal(t, 5, lists)

	text := w.read("gone.pub")
	for n := range len(text) + 1 {
		list, err := Parse(text[:n:n])
		require.Equal(t, err != nil, list == nil, "length %d", n)
	}
}
