package gss

import (
	"encoding/hex"
	"testing"

	"github.com/jcmturner/gokrb5/v8/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each row is a context of MIT Kerberos: MIT took the signature that is ours, and made the other one. The acceptor chose the
// key each time.
func TestTheSignaturesOfMITVerifyAndOursAreTheOnesItTook(t *testing.T) {
	message := []byte("a message")
	for _, row := range []struct {
		etype             int32
		key, ours, theirs string
	}{
		{18, "9c0659908ecf4ebbab3cf791e85b43c9a559e59dffee0da3864bda805cf6b0a6",
			"040404ffffffffff0000000035a7d967d5a3dfa0d1e3ffc61f09ecc1",
			"040405ffffffffff000000003372c097a30224146a9c8bbf29de8478"},
		{17, "69799970e025744ebf7cf96a576cd67f",
			"040404ffffffffff000000000b504fa2ac3bd7fe99fa3701d0fb6203",
			"040405ffffffffff00000000095a796f7a1b3f1c84d9407f8ce6f970"},
		{20, "0379130a568183690592131c91ceea60ee8b7bb4ebb30b094e293be7ccfa075e",
			"040404ffffffffff000000001b3320a923041c24c88b188645ca441dc910deee145f55274a055269",
			"040405ffffffffff00000000225cf17ce66af75aeef0e3faf3c8fd8250a49f3111d631251aa0b57d"},
		{19, "a48649ab99125e1c8ec553aa815c1b11",
			"040404ffffffffff0000000009b974d827bc7377a5f51269f93a2411db97f5a7",
			"040405ffffffffff0000000002c967855e9b5d10e11af0012f7f1ccd63374788"},
		{23, "118ff64855fce44ec660bda5b0c76741",
			"602306092a864886f71201020201011100ffffffff83b3a633d9f04d219d5a5a926349a478",
			"602306092a864886f71201020201011100ffffffff8f46b4a2260fb2de9d5a5a926349a478"},
	} {
		key, err := hex.DecodeString(row.key)
		require.NoError(t, err)
		ours, err := hex.DecodeString(row.ours)
		require.NoError(t, err)
		theirs, err := hex.DecodeString(row.theirs)
		require.NoError(t, err)
		s := signer{key: types.EncryptionKey{KeyType: row.etype, KeyValue: key}, acceptorKey: true}
		assert.NoError(t, s.verify(message, ours, initiator), "type %d", row.etype)
		assert.NoError(t, s.verify(message, theirs, acceptor), "type %d", row.etype)
		assert.ErrorIs(t, s.verify(message, theirs, initiator), errBadMIC, "type %d", row.etype)
		assert.ErrorIs(t, s.verify(message, ours[:len(ours)-1], initiator), errBadMIC, "type %d", row.etype)
	}
}

func TestALongTokenKeepsItsLength(t *testing.T) {
	for _, size := range []int{0, 100, 200, 70000} {
		body := make([]byte, size)
		got, err := unframe(frame(tokenAPReq, body), tokenAPReq)
		require.NoError(t, err)
		assert.Len(t, got, size)
	}
	for _, wrong := range []string{"60", "6080", "6084010203", "600a06092a864886f7120102", "600b06092a864886f71201020201"} {
		token, err := hex.DecodeString(wrong)
		require.NoError(t, err)
		_, err = unframe(token, tokenAPReq)
		assert.Error(t, err, wrong)
	}
}
