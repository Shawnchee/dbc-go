package client

import (
	"errors"
	"testing"

	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/common"
)

func TestBuildCreatePoolPicksInstructionByTokenType(t *testing.T) {
	badge := solana.NewWallet().PublicKey()
	p := CreatePoolParams{
		Config: solana.NewWallet().PublicKey(), BaseMint: solana.NewWallet().PublicKey(),
		Creator: solana.NewWallet().PublicKey(), Payer: solana.NewWallet().PublicKey(),
		Name: "n", Symbol: "s", URI: "u", TokenBadge: &badge,
	}
	metaplex := solana.MustPublicKeyFromBase58(common.MetadataProgram)

	// Account counts and slots follow the IDL account lists. The quote program differs
	// from the base program so swapped slots fail.
	cases := []struct {
		tokenType    uint8
		quoteProgram solana.PublicKey
		accounts     int
		quoteSlot    int
		baseSlot     int
		baseProgram  solana.PublicKey
		hasMetaplex  bool
	}{
		{tokenTypeSplToken, solana.Token2022ProgramID, 16 + 1, 11, 12, solana.TokenProgramID, true},
		{tokenTypeToken2022, solana.TokenProgramID, 14 + 1, 9, 10, solana.Token2022ProgramID, false},
	}
	for _, c := range cases {
		ix, err := buildCreatePool(p, c.tokenType, solana.WrappedSol, c.quoteProgram)
		if err != nil {
			t.Fatalf("token type %d: %v", c.tokenType, err)
		}
		accs := ix.Accounts()
		if len(accs) != c.accounts {
			t.Fatalf("token type %d: %d accounts, want %d", c.tokenType, len(accs), c.accounts)
		}
		if got := accs[c.quoteSlot].PublicKey; !got.Equals(c.quoteProgram) {
			t.Errorf("token type %d: quote token program %s, want %s", c.tokenType, got, c.quoteProgram)
		}
		if got := accs[c.baseSlot].PublicKey; !got.Equals(c.baseProgram) {
			t.Errorf("token type %d: base token program %s, want %s", c.tokenType, got, c.baseProgram)
		}
		if got := accs[3]; !got.PublicKey.Equals(p.BaseMint) || !got.IsSigner || !got.IsWritable {
			t.Errorf("token type %d: base mint meta %+v, want writable signer", c.tokenType, got)
		}
		if got := accs[len(accs)-1]; !got.PublicKey.Equals(badge) || got.IsSigner || got.IsWritable {
			t.Errorf("token type %d: last account %+v, want the read-only token badge", c.tokenType, got)
		}
		found := false
		for _, a := range accs {
			found = found || a.PublicKey.Equals(metaplex)
		}
		if found != c.hasMetaplex {
			t.Errorf("token type %d: Metaplex program present = %v, want %v", c.tokenType, found, c.hasMetaplex)
		}
	}

	if _, err := buildCreatePool(p, 2, solana.WrappedSol, solana.TokenProgramID); !errors.Is(err, ErrUnsupported) {
		t.Errorf("token type 2: err = %v, want ErrUnsupported", err)
	}
}

func TestRejectTransferHookConfig(t *testing.T) {
	hook := append(append([]byte{}, dbc.ConfigWithTransferHookDiscriminator...), make([]byte, 64)...)
	if err := rejectTransferHookConfig(hook); !errors.Is(err, ErrUnsupported) {
		t.Errorf("transfer-hook config: err = %v, want ErrUnsupported", err)
	}
	plain := append(append([]byte{}, dbc.PoolConfigDiscriminator...), make([]byte, 64)...)
	if err := rejectTransferHookConfig(plain); err != nil {
		t.Errorf("pool config: err = %v, want nil", err)
	}
}
