//go:build integration

package e2e

import (
	"context"
	"math/big"
	"strconv"
	"testing"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	associatedtokenaccount "github.com/gagliardetto/solana-go/programs/associated-token-account"
	"github.com/gagliardetto/solana-go/programs/system"
	"github.com/gagliardetto/solana-go/programs/token"
	"github.com/gagliardetto/solana-go/rpc"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/helpers"
	"github.com/MeteoraAg/dbc-go/instructions"
	"github.com/MeteoraAg/dbc-go/internal/testvalidator"
)

// TestCreatePoolAndSwap creates a SOL-quoted pool, buys with 0.1 SOL and checks the result on chain.
func TestCreatePoolAndSwap(t *testing.T) {
	v := testvalidator.Start(t)
	ctx := context.Background()
	payer := v.Payer
	quoteMint := solana.WrappedSol

	// No hand-written create_config builder exists, so use the generated one and fix its data.
	config := solana.NewWallet()
	params := testConfigParameters()
	built, err := dbc.NewCreateConfig2InstructionBuilder().
		SetConfigParameters(params).
		SetConfigAccount(config.PublicKey()).
		SetFeeClaimerAccount(payer.PublicKey()).
		SetLeftoverReceiverAccount(payer.PublicKey()).
		SetQuoteMintAccount(quoteMint).
		SetPayerAccount(payer.PublicKey()).
		SetSystemProgramAccount(solana.SystemProgramID).
		SetEventAuthorityAccount(helpers.DeriveEventAuthorityPDA()).
		SetProgramAccount(dbc.ProgramID).
		ValidateAndBuild()
	if err != nil {
		t.Fatalf("build create_config2: %v", err)
	}
	createConfig, err := withCorrectConfigData(built, params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Send(ctx, []solana.Instruction{createConfig}, payer, config.PrivateKey); err != nil {
		t.Fatalf("create config: %v", err)
	}

	// The program creates the base mint at this new keypair's address.
	baseMint := solana.NewWallet()
	pool := helpers.DeriveDbcPoolPDA(quoteMint, baseMint.PublicKey(), config.PublicKey())
	baseVault := helpers.DeriveTokenVaultPDA(pool, baseMint.PublicKey())
	quoteVault := helpers.DeriveTokenVaultPDA(pool, quoteMint)
	createPool := instructions.InitializeVirtualPoolWithSplToken(
		config.PublicKey(), payer.PublicKey(), baseMint.PublicKey(), quoteMint,
		pool, baseVault, quoteVault, helpers.DeriveMintMetadataPDA(baseMint.PublicKey()),
		payer.PublicKey(), "Test Token", "TEST", "https://example.com/test.json",
	)
	if _, err := v.Send(ctx, []solana.Instruction{createPool}, payer, baseMint.PrivateKey); err != nil {
		t.Fatalf("create pool: %v", err)
	}

	// Wrap exactly amountIn lamports as wSOL, then buy.
	const amountIn = uint64(100_000_000) // 0.1 SOL
	wsolATA, _, err := solana.FindAssociatedTokenAddress(payer.PublicKey(), quoteMint)
	if err != nil {
		t.Fatal(err)
	}
	baseATA, _, err := solana.FindAssociatedTokenAddress(payer.PublicKey(), baseMint.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	baseVaultBefore := tokenBalance(t, v, baseVault)
	quoteVaultBefore := tokenBalance(t, v, quoteVault)

	swapIxs := []solana.Instruction{
		associatedtokenaccount.NewCreateInstruction(payer.PublicKey(), payer.PublicKey(), quoteMint).Build(),
		system.NewTransferInstruction(amountIn, payer.PublicKey(), wsolATA).Build(),
		token.NewSyncNativeInstruction(wsolATA).Build(),
		associatedtokenaccount.NewCreateInstruction(payer.PublicKey(), payer.PublicKey(), baseMint.PublicKey()).Build(),
		// The DBC program ID in the referral slot means "no referral".
		instructions.Swap(
			config.PublicKey(), pool, wsolATA, baseATA, baseVault, quoteVault,
			baseMint.PublicKey(), quoteMint, payer.PublicKey(), dbc.ProgramID,
			amountIn, 1,
		),
	}
	sig, err := v.Send(ctx, swapIxs, payer)
	if err != nil {
		t.Fatalf("swap: %v", err)
	}
	baseOut := tokenBalance(t, v, baseATA)
	t.Logf("swap %s: paid %d lamports, received %d base units", sig, amountIn, baseOut)
	if baseOut == 0 {
		t.Fatal("swap gave the buyer no base tokens")
	}
	if got := tokenBalance(t, v, wsolATA); got != 0 {
		t.Errorf("buyer wSOL left = %d, want 0 (exact-in spends all of amountIn)", got)
	}
	// Trading fees stay in the quote vault until claimed, so it grows by the full input.
	if got := tokenBalance(t, v, quoteVault) - quoteVaultBefore; got != amountIn {
		t.Errorf("quote vault grew by %d, want %d", got, amountIn)
	}
	if got := baseVaultBefore - tokenBalance(t, v, baseVault); got != baseOut {
		t.Errorf("base vault shrank by %d, want %d (what the buyer received)", got, baseOut)
	}

	// Fees are taken in quote, so amountIn = reserve + trading fee + protocol fee.
	state := readPool(t, v, pool).PoolState
	m := state.Metrics
	if m.TotalTradingQuoteFee == 0 {
		t.Error("pool recorded no trading fee")
	}
	if got := state.QuoteReserve + m.TotalTradingQuoteFee + m.TotalProtocolQuoteFee; got != amountIn {
		t.Errorf("quote reserve + fees = %d, want %d", got, amountIn)
	}
	if state.SqrtPrice.BigInt().Cmp(params.SqrtStartPrice.BigInt()) <= 0 {
		t.Errorf("sqrt price %s did not rise above start %s", state.SqrtPrice, params.SqrtStartPrice)
	}
}

// readPool fetches and decodes a VirtualPool account with the generated decoder.
func readPool(t *testing.T, v *testvalidator.Validator, pool solana.PublicKey) dbc.VirtualPool {
	t.Helper()
	acc, err := v.RPC.GetAccountInfoWithOpts(context.Background(), pool, &rpc.GetAccountInfoOpts{Commitment: rpc.CommitmentConfirmed})
	if err != nil {
		t.Fatalf("get pool %s: %v", pool, err)
	}
	var out dbc.VirtualPool
	if err := bin.NewBorshDecoder(acc.Value.Data.GetBinary()).Decode(&out); err != nil {
		t.Fatalf("decode pool: %v", err)
	}
	return out
}

// testConfigParameters mirrors the program repo's full_flow_with_sol config:
// 0.25% fee, 16-point curve, migrates to DAMM v2 at 5 SOL.
func testConfigParameters() dbc.ConfigParameters {
	minSqrtPrice := big.NewInt(4295048016)
	maxSqrtPrice, _ := new(big.Int).SetString("79226673521066979257578248091", 10)
	u64Max := new(big.Int).SetUint64(^uint64(0))

	curve := make([]dbc.LiquidityDistributionParameters, 0, 16)
	for i := int64(1); i <= 16; i++ {
		sqrtPrice := new(big.Int).Div(new(big.Int).Mul(maxSqrtPrice, big.NewInt(i*5)), big.NewInt(100))
		if i == 16 {
			sqrtPrice = maxSqrtPrice
		}
		curve = append(curve, dbc.LiquidityDistributionParameters{
			SqrtPrice: toUint128(sqrtPrice),
			Liquidity: toUint128(new(big.Int).Lsh(u64Max, uint(30+i))),
		})
	}

	return dbc.ConfigParameters{
		PoolFees: dbc.PoolFeeParameters{
			BaseFee: dbc.BaseFeeParameters{CliffFeeNumerator: 2_500_000}, // 0.25% of 1e9
		},
		CollectFeeMode:          0, // fees in the quote token
		MigrationOption:         1, // DAMM v2
		ActivationType:          0, // slot
		TokenType:               0, // SPL Token
		TokenDecimal:            6,
		MigrationQuoteThreshold: 5_000_000_000, // 5 SOL
		PartnerPermanentLockedLiquidityPercentage: 95,
		CreatorPermanentLockedLiquidityPercentage: 5,
		SqrtStartPrice: toUint128(new(big.Int).Lsh(minSqrtPrice, 32)),
		Curve:          curve,
	}
}

// toUint128 converts a non-negative big.Int below 2^128 to a Borsh u128.
func toUint128(x *big.Int) bin.Uint128 {
	lo := new(big.Int).And(x, new(big.Int).SetUint64(^uint64(0)))
	return bin.Uint128{Lo: lo.Uint64(), Hi: new(big.Int).Rsh(x, 64).Uint64()}
}

// tokenBalance returns the raw token amount held by a token account.
func tokenBalance(t *testing.T, v *testvalidator.Validator, account solana.PublicKey) uint64 {
	t.Helper()
	res, err := v.RPC.GetTokenAccountBalance(context.Background(), account, rpc.CommitmentConfirmed)
	if err != nil {
		t.Fatalf("token balance of %s: %v", account, err)
	}
	n, err := strconv.ParseUint(res.Value.Amount, 10, 64)
	if err != nil {
		t.Fatalf("parse token balance %q: %v", res.Value.Amount, err)
	}
	return n
}
