package instructions

import (
	"bytes"
	"testing"

	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/common"
	"github.com/MeteoraAg/dbc-go/helpers"
)

// Each test builds the same instruction with an original builder and the generated one,
// and requires identical program, data and accounts. The client sends the generated claim
// and transfer builders on a validator, so equality carries that proof to the originals.
// The original Swap and pool builders are sent directly in e2e/swap_test.go.

var (
	key            = func() solana.PublicKey { return solana.NewWallet().PublicKey() }
	poolAuthority  = helpers.DerivePoolAuthorityPDA()
	eventAuthority = helpers.DeriveEventAuthorityPDA()
	tokenProgram   = solana.TokenProgramID
)

func TestSwapMatchesGenerated(t *testing.T) {
	config, pool, in, out, bv, qv, bm, qm, payer := key(), key(), key(), key(), key(), key(), key(), key(), key()
	old := Swap(config, pool, in, out, bv, qv, bm, qm, payer, dbc.ProgramID, 7, 5)
	gen := dbc.NewSwapInstructionBuilder().
		SetParams(dbc.SwapParameters{AmountIn: 7, MinimumAmountOut: 5}).
		SetPoolAuthorityAccount(poolAuthority).SetConfigAccount(config).SetPoolAccount(pool).
		SetInputTokenAccountAccount(in).SetOutputTokenAccountAccount(out).
		SetBaseVaultAccount(bv).SetQuoteVaultAccount(qv).SetBaseMintAccount(bm).SetQuoteMintAccount(qm).
		SetPayerAccount(payer).SetTokenBaseProgramAccount(tokenProgram).SetTokenQuoteProgramAccount(tokenProgram).
		SetReferralTokenAccountAccount(dbc.ProgramID).
		SetEventAuthorityAccount(eventAuthority).SetProgramAccount(dbc.ProgramID).Build()
	// The original marks the payer writable; the IDL does not. Kept for compatibility.
	sameInstruction(t, old, gen, map[int]bool{9: true})

	// A zero referral key means no referral, the same as passing the program ID.
	noRef := Swap(config, pool, in, out, bv, qv, bm, qm, payer, solana.PublicKey{}, 7, 5)
	sameInstruction(t, noRef, old, nil)
}

func TestInitializeVirtualPoolWithSplTokenMatchesGenerated(t *testing.T) {
	config, creator, bm, qm, pool, bv, qv, meta, payer := key(), key(), key(), key(), key(), key(), key(), key(), key()
	old := InitializeVirtualPoolWithSplToken(config, creator, bm, qm, pool, bv, qv, meta, payer, "Name", "SYM", "https://x")
	gen := dbc.NewInitializeVirtualPoolWithSplTokenInstructionBuilder().
		SetParams(dbc.InitializePoolParameters{Name: "Name", Symbol: "SYM", Uri: "https://x"}).
		SetConfigAccount(config).SetPoolAuthorityAccount(poolAuthority).SetCreatorAccount(creator).
		SetBaseMintAccount(bm).SetQuoteMintAccount(qm).SetPoolAccount(pool).
		SetBaseVaultAccount(bv).SetQuoteVaultAccount(qv).SetMintMetadataAccount(meta).
		SetMetadataProgramAccount(solana.MustPublicKeyFromBase58(common.MetadataProgram)).
		SetPayerAccount(payer).SetTokenQuoteProgramAccount(tokenProgram).SetTokenProgramAccount(tokenProgram).
		SetSystemProgramAccount(solana.SystemProgramID).
		SetEventAuthorityAccount(eventAuthority).SetProgramAccount(dbc.ProgramID).Build()
	sameInstruction(t, old, gen, nil)
}

func TestClaimCreatorTradingFeeMatchesGenerated(t *testing.T) {
	pool, a, b, bv, qv, bm, qm, creator := key(), key(), key(), key(), key(), key(), key(), key()
	old := ClaimCreatorTradingFee(pool, a, b, bv, qv, bm, qm, creator, 3, 4)
	gen := dbc.NewClaimCreatorTradingFeeInstructionBuilder().
		SetMaxBaseAmount(3).SetMaxQuoteAmount(4).
		SetPoolAuthorityAccount(poolAuthority).SetPoolAccount(pool).
		SetTokenAAccountAccount(a).SetTokenBAccountAccount(b).
		SetBaseVaultAccount(bv).SetQuoteVaultAccount(qv).SetBaseMintAccount(bm).SetQuoteMintAccount(qm).
		SetCreatorAccount(creator).SetTokenBaseProgramAccount(tokenProgram).SetTokenQuoteProgramAccount(tokenProgram).
		SetEventAuthorityAccount(eventAuthority).SetProgramAccount(dbc.ProgramID).Build()
	sameInstruction(t, old, gen, nil)
}

func TestClaimPartnerTradingFeeMatchesGenerated(t *testing.T) {
	config, pool, a, b, bv, qv, bm, qm, claimer := key(), key(), key(), key(), key(), key(), key(), key(), key()
	old := ClaimPartnerTradingFee(config, pool, a, b, bv, qv, bm, qm, claimer, 3, 4)
	gen := dbc.NewClaimTradingFeeInstructionBuilder().
		SetMaxAmountA(3).SetMaxAmountB(4).
		SetPoolAuthorityAccount(poolAuthority).SetConfigAccount(config).SetPoolAccount(pool).
		SetTokenAAccountAccount(a).SetTokenBAccountAccount(b).
		SetBaseVaultAccount(bv).SetQuoteVaultAccount(qv).SetBaseMintAccount(bm).SetQuoteMintAccount(qm).
		SetFeeClaimerAccount(claimer).SetTokenBaseProgramAccount(tokenProgram).SetTokenQuoteProgramAccount(tokenProgram).
		SetEventAuthorityAccount(eventAuthority).SetProgramAccount(dbc.ProgramID).Build()
	sameInstruction(t, old, gen, nil)
}

func TestTransferPoolCreatorMatchesGenerated(t *testing.T) {
	pool, config, creator, newCreator, meta := key(), key(), key(), key(), key()
	old := TransferPoolCreator(pool, config, creator, newCreator, meta)
	b := dbc.NewTransferPoolCreatorInstructionBuilder().
		SetVirtualPoolAccount(pool).SetConfigAccount(config).SetCreatorAccount(creator).SetNewCreatorAccount(newCreator).
		SetEventAuthorityAccount(eventAuthority).SetProgramAccount(dbc.ProgramID)
	// The migration metadata is a remaining account, which the IDL does not list.
	b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(meta))
	sameInstruction(t, old, b.Build(), nil)
}

// sameInstruction compares program, data and every account's key and flags, except the
// writable flag at the indexes in writableDiff, which must differ.
func sameInstruction(t *testing.T, old, gen solana.Instruction, writableDiff map[int]bool) {
	t.Helper()
	if !old.ProgramID().Equals(gen.ProgramID()) {
		t.Errorf("program %s, generated %s", old.ProgramID(), gen.ProgramID())
	}
	od, err := old.Data()
	if err != nil {
		t.Fatal(err)
	}
	gd, err := gen.Data()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(od, gd) {
		t.Errorf("data % x, generated % x", od, gd)
	}
	oa, ga := old.Accounts(), gen.Accounts()
	if len(oa) != len(ga) {
		t.Fatalf("%d accounts, generated %d", len(oa), len(ga))
	}
	for i := range oa {
		o, g := oa[i], ga[i]
		if !o.PublicKey.Equals(g.PublicKey) || o.IsSigner != g.IsSigner {
			t.Errorf("account %d: %s signer=%v, generated %s signer=%v", i, o.PublicKey, o.IsSigner, g.PublicKey, g.IsSigner)
		}
		if (o.IsWritable != g.IsWritable) != writableDiff[i] {
			t.Errorf("account %d: writable=%v, generated %v", i, o.IsWritable, g.IsWritable)
		}
	}
}
