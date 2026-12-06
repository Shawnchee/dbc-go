package client

import (
	"bytes"
	"context"
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"
	"github.com/gagliardetto/solana-go/rpc"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/common"
	"github.com/MeteoraAg/dbc-go/helpers"
)

// Config token_type values for the base mint (state/config.rs TokenType).
const (
	tokenTypeSplToken  = 0
	tokenTypeToken2022 = 1
)

// CreatePoolParams is the input to CreatePool.
type CreatePoolParams struct {
	// Config is the pool config the pool trades on.
	Config solana.PublicKey
	// BaseMint is the address of a new keypair; the program creates the mint there, so it must sign.
	BaseMint solana.PublicKey
	// Creator becomes the pool creator and signs.
	Creator solana.PublicKey
	// Payer pays rent and any pool creation fee, and signs.
	Payer solana.PublicKey
	// Name, Symbol and URI go into the base mint's metadata: a Metaplex metadata
	// account for SPL Token, the mint's own metadata extension for Token-2022.
	Name   string
	Symbol string
	URI    string
	// TokenBadge is the quote mint's token badge, needed only when the mint is not
	// supported without one (utils/token.rs get_mint_score). Nil passes none.
	TokenBadge *solana.PublicKey
}

// CreatePool returns the instructions that create a pool and its new base mint.
// The config's token type decides the base mint's program: SPL Token or Token-2022.
// Transfer-hook configs return ErrUnsupported. A config with a non-zero base mint
// transfer fee creates a pool that SwapQuote cannot price. It reads the config and the quote mint.
func (c *DbcClient) CreatePool(ctx context.Context, p CreatePoolParams) ([]solana.Instruction, error) {
	cfg, err := c.poolConfigForCreate(ctx, p.Config)
	if err != nil {
		return nil, err
	}
	programs, err := c.tokenPrograms(ctx, cfg.QuoteMint)
	if err != nil {
		return nil, err
	}
	ix, err := buildCreatePool(p, cfg.TokenType, cfg.QuoteMint, programs[0])
	if err != nil {
		return nil, err
	}
	return []solana.Instruction{ix}, nil
}

// poolConfigForCreate reads a config like GetPoolConfig, but names a transfer-hook config
// (a separate account type) as unsupported instead of failing on its discriminator.
func (c *DbcClient) poolConfigForCreate(ctx context.Context, config solana.PublicKey) (*dbc.PoolConfig, error) {
	acc, err := c.rpc.GetAccountInfoWithOpts(ctx, config, &rpc.GetAccountInfoOpts{Commitment: commitment})
	if err != nil {
		return nil, fmt.Errorf("dbc client: config %s: %w", config, err)
	}
	if !acc.Value.Owner.Equals(dbc.ProgramID) {
		return nil, fmt.Errorf("dbc client: config %s: owned by %s, not the DBC program", config, acc.Value.Owner)
	}
	data := acc.GetBinary()
	if err := rejectTransferHookConfig(data); err != nil {
		return nil, fmt.Errorf("%w: config %s", err, config)
	}
	var out dbc.PoolConfig
	if err := bin.NewBorshDecoder(data).Decode(&out); err != nil {
		return nil, fmt.Errorf("dbc client: config %s: %w", config, err)
	}
	return &out, nil
}

// rejectTransferHookConfig returns ErrUnsupported for ConfigWithTransferHook account data.
func rejectTransferHookConfig(data []byte) error {
	if bytes.HasPrefix(data, dbc.ConfigWithTransferHookDiscriminator) {
		return fmt.Errorf("%w: transfer-hook config", ErrUnsupported)
	}
	return nil
}

// buildCreatePool picks the pool creation instruction for the config's token type.
func buildCreatePool(p CreatePoolParams, tokenType uint8, quoteMint, quoteProgram solana.PublicKey) (solana.Instruction, error) {
	pool := helpers.DeriveDbcPoolPDA(quoteMint, p.BaseMint, p.Config)
	params := dbc.InitializePoolParameters{Name: p.Name, Symbol: p.Symbol, Uri: p.URI}
	baseVault := helpers.DeriveTokenVaultPDA(pool, p.BaseMint)
	quoteVault := helpers.DeriveTokenVaultPDA(pool, quoteMint)

	switch tokenType {
	case tokenTypeSplToken:
		b := dbc.NewInitializeVirtualPoolWithSplTokenInstructionBuilder().
			SetParams(params).
			SetConfigAccount(p.Config).
			SetPoolAuthorityAccount(poolAuthority).
			SetCreatorAccount(p.Creator).
			SetBaseMintAccount(p.BaseMint).
			SetQuoteMintAccount(quoteMint).
			SetPoolAccount(pool).
			SetBaseVaultAccount(baseVault).
			SetQuoteVaultAccount(quoteVault).
			SetMintMetadataAccount(helpers.DeriveMintMetadataPDA(p.BaseMint)).
			SetMetadataProgramAccount(solana.MustPublicKeyFromBase58(common.MetadataProgram)).
			SetPayerAccount(p.Payer).
			SetTokenQuoteProgramAccount(quoteProgram).
			SetTokenProgramAccount(solana.TokenProgramID).
			SetSystemProgramAccount(solana.SystemProgramID).
			SetEventAuthorityAccount(eventAuthority).
			SetProgramAccount(dbc.ProgramID)
		if p.TokenBadge != nil {
			b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(*p.TokenBadge))
		}
		ix, err := b.ValidateAndBuild()
		if err != nil {
			return nil, fmt.Errorf("dbc client: build initialize_virtual_pool_with_spl_token: %w", err)
		}
		return ix, nil
	case tokenTypeToken2022:
		// Same accounts as SPL minus Metaplex: the program writes the metadata into the mint.
		b := dbc.NewInitializeVirtualPoolWithToken2022InstructionBuilder().
			SetParams(params).
			SetConfigAccount(p.Config).
			SetPoolAuthorityAccount(poolAuthority).
			SetCreatorAccount(p.Creator).
			SetBaseMintAccount(p.BaseMint).
			SetQuoteMintAccount(quoteMint).
			SetPoolAccount(pool).
			SetBaseVaultAccount(baseVault).
			SetQuoteVaultAccount(quoteVault).
			SetPayerAccount(p.Payer).
			SetTokenQuoteProgramAccount(quoteProgram).
			SetTokenProgramAccount(solana.Token2022ProgramID).
			SetSystemProgramAccount(solana.SystemProgramID).
			SetEventAuthorityAccount(eventAuthority).
			SetProgramAccount(dbc.ProgramID)
		if p.TokenBadge != nil {
			b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(*p.TokenBadge))
		}
		ix, err := b.ValidateAndBuild()
		if err != nil {
			return nil, fmt.Errorf("dbc client: build initialize_virtual_pool_with_token2022: %w", err)
		}
		return ix, nil
	default:
		return nil, fmt.Errorf("%w: config token type %d", ErrUnsupported, tokenType)
	}
}
