package client

import (
	"context"
	"fmt"

	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/helpers"
)

// ClaimCreatorTradingFeeParams is the input to ClaimCreatorTradingFee.
type ClaimCreatorTradingFeeParams struct {
	// Pool is the pool to claim from.
	Pool solana.PublicKey
	// Creator is the pool creator. It signs, pays for token account creation, and receives the fees.
	Creator solana.PublicKey
	// MaxBaseAmount and MaxQuoteAmount cap the claim; math.MaxUint64 claims everything.
	MaxBaseAmount  uint64
	MaxQuoteAmount uint64
}

// ClaimCreatorTradingFee returns the instructions that send the creator's unclaimed trading
// fees to the creator's token accounts, creating them if missing. It reads the pool, its
// config and both mints.
func (c *DbcClient) ClaimCreatorTradingFee(ctx context.Context, p ClaimCreatorTradingFeeParams) ([]solana.Instruction, error) {
	a, err := c.claimAccounts(ctx, p.Pool, p.Creator)
	if err != nil {
		return nil, err
	}
	ix, err := dbc.NewClaimCreatorTradingFeeInstructionBuilder().
		SetMaxBaseAmount(p.MaxBaseAmount).
		SetMaxQuoteAmount(p.MaxQuoteAmount).
		SetPoolAuthorityAccount(poolAuthority).
		SetPoolAccount(p.Pool).
		SetTokenAAccountAccount(a.baseATA).
		SetTokenBAccountAccount(a.quoteATA).
		SetBaseVaultAccount(a.pool.BaseVault).
		SetQuoteVaultAccount(a.pool.QuoteVault).
		SetBaseMintAccount(a.pool.BaseMint).
		SetQuoteMintAccount(a.quoteMint).
		SetCreatorAccount(p.Creator).
		SetTokenBaseProgramAccount(a.baseProgram).
		SetTokenQuoteProgramAccount(a.quoteProgram).
		SetEventAuthorityAccount(eventAuthority).
		SetProgramAccount(dbc.ProgramID).
		ValidateAndBuild()
	if err != nil {
		return nil, fmt.Errorf("dbc client: build claim_creator_trading_fee: %w", err)
	}
	return append(a.createATAs, ix), nil
}

// ClaimPartnerTradingFeeParams is the input to ClaimPartnerTradingFee.
type ClaimPartnerTradingFeeParams struct {
	// Pool is the pool to claim from.
	Pool solana.PublicKey
	// FeeClaimer is the config's fee claimer. It signs, pays for token account creation, and receives the fees.
	FeeClaimer solana.PublicKey
	// MaxBaseAmount and MaxQuoteAmount cap the claim; math.MaxUint64 claims everything.
	MaxBaseAmount  uint64
	MaxQuoteAmount uint64
}

// ClaimPartnerTradingFee returns the instructions that send the partner's unclaimed trading
// fees to the fee claimer's token accounts, creating them if missing. It reads the pool,
// its config and both mints.
func (c *DbcClient) ClaimPartnerTradingFee(ctx context.Context, p ClaimPartnerTradingFeeParams) ([]solana.Instruction, error) {
	a, err := c.claimAccounts(ctx, p.Pool, p.FeeClaimer)
	if err != nil {
		return nil, err
	}
	ix, err := dbc.NewClaimTradingFeeInstructionBuilder().
		SetMaxAmountA(p.MaxBaseAmount).
		SetMaxAmountB(p.MaxQuoteAmount).
		SetPoolAuthorityAccount(poolAuthority).
		SetConfigAccount(a.pool.Config).
		SetPoolAccount(p.Pool).
		SetTokenAAccountAccount(a.baseATA).
		SetTokenBAccountAccount(a.quoteATA).
		SetBaseVaultAccount(a.pool.BaseVault).
		SetQuoteVaultAccount(a.pool.QuoteVault).
		SetBaseMintAccount(a.pool.BaseMint).
		SetQuoteMintAccount(a.quoteMint).
		SetFeeClaimerAccount(p.FeeClaimer).
		SetTokenBaseProgramAccount(a.baseProgram).
		SetTokenQuoteProgramAccount(a.quoteProgram).
		SetEventAuthorityAccount(eventAuthority).
		SetProgramAccount(dbc.ProgramID).
		ValidateAndBuild()
	if err != nil {
		return nil, fmt.Errorf("dbc client: build claim_trading_fee: %w", err)
	}
	return append(a.createATAs, ix), nil
}

// claimAccounts holds what both fee claims need.
type claimAccounts struct {
	pool                      *dbc.PoolState
	quoteMint                 solana.PublicKey
	baseProgram, quoteProgram solana.PublicKey
	baseATA, quoteATA         solana.PublicKey
	createATAs                []solana.Instruction
}

// claimAccounts reads the pool, its config and mints, and prepares receiver's token accounts.
func (c *DbcClient) claimAccounts(ctx context.Context, poolAddress, receiver solana.PublicKey) (*claimAccounts, error) {
	p, err := c.GetPool(ctx, poolAddress)
	if err != nil {
		return nil, err
	}
	pool := &p.PoolState
	cfg, err := c.GetPoolConfig(ctx, pool.Config)
	if err != nil {
		return nil, err
	}
	programs, err := c.tokenPrograms(ctx, pool.BaseMint, cfg.QuoteMint)
	if err != nil {
		return nil, err
	}
	a := &claimAccounts{pool: pool, quoteMint: cfg.QuoteMint, baseProgram: programs[0], quoteProgram: programs[1]}
	createBase, baseATA, err := createATA(receiver, receiver, pool.BaseMint, a.baseProgram)
	if err != nil {
		return nil, err
	}
	createQuote, quoteATA, err := createATA(receiver, receiver, cfg.QuoteMint, a.quoteProgram)
	if err != nil {
		return nil, err
	}
	a.baseATA, a.quoteATA = baseATA, quoteATA
	a.createATAs = []solana.Instruction{createBase, createQuote}
	return a, nil
}

// TransferPoolCreatorParams is the input to TransferPoolCreator.
type TransferPoolCreatorParams struct {
	// Pool is the pool whose creator changes.
	Pool solana.PublicKey
	// Creator is the current creator and signs.
	Creator solana.PublicKey
	// NewCreator becomes the creator; it must differ from Creator.
	NewCreator solana.PublicKey
}

// TransferPoolCreator returns the instruction that makes NewCreator the pool's creator. It reads the pool.
func (c *DbcClient) TransferPoolCreator(ctx context.Context, p TransferPoolCreatorParams) (solana.Instruction, error) {
	if p.NewCreator.Equals(p.Creator) {
		return nil, fmt.Errorf("dbc client: new creator equals creator")
	}
	pool, err := c.GetPool(ctx, p.Pool)
	if err != nil {
		return nil, err
	}
	b := dbc.NewTransferPoolCreatorInstructionBuilder().
		SetVirtualPoolAccount(p.Pool).
		SetConfigAccount(pool.PoolState.Config).
		SetCreatorAccount(p.Creator).
		SetNewCreatorAccount(p.NewCreator).
		SetEventAuthorityAccount(eventAuthority).
		SetProgramAccount(dbc.ProgramID)
	// Read only for a pool migrated to DAMM v1; passed always, as the TypeScript SDK does.
	b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(helpers.DeriveDammV1MigrationMetadataPda(p.Pool)))
	ix, err := b.ValidateAndBuild()
	if err != nil {
		return nil, fmt.Errorf("dbc client: build transfer_pool_creator: %w", err)
	}
	return ix, nil
}
