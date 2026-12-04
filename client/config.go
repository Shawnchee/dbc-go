package client

import (
	"context"
	"fmt"

	bin "github.com/gagliardetto/binary"
	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// CreateConfigParams is the input to CreateConfig.
type CreateConfigParams struct {
	// Config is the address of a new keypair; it must sign the transaction.
	Config solana.PublicKey
	// FeeClaimer is the partner who claims trading fees for pools on this config.
	FeeClaimer solana.PublicKey
	// LeftoverReceiver receives base tokens left in the pool after migration.
	LeftoverReceiver solana.PublicKey
	// QuoteMint is the token pools on this config are priced in, such as wrapped SOL.
	QuoteMint solana.PublicKey
	// Payer pays rent for the config account and signs.
	Payer solana.PublicKey
	// Parameters holds every config setting create_config2 takes.
	Parameters dbc.ConfigParameters
	// TransferFee sets a Token-2022 transfer fee on base mints of pools on this config, or nil for none.
	TransferFee *dbc.TransferFeeParameters
	// TokenBadge is the quote mint's token badge, needed only when the mint is not
	// supported without one (utils/token.rs get_mint_score). Nil passes none.
	TokenBadge *solana.PublicKey
}

// CreateConfig returns a create_config2 instruction for a new pool config. It makes no RPC call.
func (c *DbcClient) CreateConfig(_ context.Context, p CreateConfigParams) (solana.Instruction, error) {
	b := dbc.NewCreateConfig2InstructionBuilder().
		SetConfigAccount(p.Config).
		SetFeeClaimerAccount(p.FeeClaimer).
		SetLeftoverReceiverAccount(p.LeftoverReceiver).
		SetQuoteMintAccount(p.QuoteMint).
		SetPayerAccount(p.Payer).
		SetSystemProgramAccount(solana.SystemProgramID).
		SetEventAuthorityAccount(eventAuthority).
		SetProgramAccount(dbc.ProgramID)
	if p.TokenBadge != nil {
		b.AccountMetaSlice = append(b.AccountMetaSlice, solana.Meta(*p.TokenBadge))
	}
	built, err := b.ValidateAndBuild()
	if err != nil {
		return nil, fmt.Errorf("dbc client: build create_config2: %w", err)
	}
	// The generated encoder drops the option byte of nested option fields, so encode the data here.
	data, err := encodeCreateConfig2(p.Parameters, p.TransferFee)
	if err != nil {
		return nil, err
	}
	return solana.NewInstruction(dbc.ProgramID, built.Accounts(), data), nil
}

// The wire types below copy the generated ones and add the bin:"optional" tag that
// @codama/renderers-go 2.1.0 leaves off option fields inside structs. Without it a nil
// option is written as a zero struct and a set one has no Some byte. A test checks the
// copies keep the generated field list.

type poolFeeParametersWire struct {
	BaseFee    dbc.BaseFeeParameters
	DynamicFee *dbc.DynamicFeeParameters `bin:"optional"`
}

type configParametersWire struct {
	PoolFees                                  poolFeeParametersWire
	CollectFeeMode                            uint8
	MigrationOption                           uint8
	ActivationType                            uint8
	TokenType                                 uint8
	TokenDecimal                              uint8
	PartnerLiquidityPercentage                uint8
	PartnerPermanentLockedLiquidityPercentage uint8
	CreatorLiquidityPercentage                uint8
	CreatorPermanentLockedLiquidityPercentage uint8
	MigrationQuoteThreshold                   uint64
	SqrtStartPrice                            bin.Uint128
	LockedVesting                             dbc.LockedVestingParams
	MigrationFeeOption                        uint8
	TokenSupply                               *dbc.TokenSupplyParams `bin:"optional"`
	CreatorTradingFeePercentage               uint8
	TokenUpdateAuthority                      uint8
	MigrationFee                              dbc.MigrationFee
	MigratedPoolFee                           dbc.MigratedPoolFee
	PoolCreationFee                           uint64
	PartnerLiquidityVestingInfo               dbc.LiquidityVestingInfoParams
	CreatorLiquidityVestingInfo               dbc.LiquidityVestingInfoParams
	MigratedPoolBaseFeeMode                   uint8
	MigratedPoolMarketCapFeeSchedulerParams   dbc.MigratedPoolMarketCapFeeSchedulerParams
	EnableFirstSwapWithMinFee                 bool
	CompoundingFeeBps                         uint16
	Padding                                   [2]uint8
	Curve                                     []dbc.LiquidityDistributionParameters
}

type createConfig2Args struct {
	ConfigParameters      configParametersWire
	TransferFeeParameters *dbc.TransferFeeParameters `bin:"optional"`
}

// encodeCreateConfig2 returns the create_config2 instruction data: discriminator, then Borsh args.
func encodeCreateConfig2(p dbc.ConfigParameters, transferFee *dbc.TransferFeeParameters) ([]byte, error) {
	args := createConfig2Args{
		ConfigParameters: configParametersWire{
			PoolFees:                   poolFeeParametersWire{BaseFee: p.PoolFees.BaseFee, DynamicFee: p.PoolFees.DynamicFee},
			CollectFeeMode:             p.CollectFeeMode,
			MigrationOption:            p.MigrationOption,
			ActivationType:             p.ActivationType,
			TokenType:                  p.TokenType,
			TokenDecimal:               p.TokenDecimal,
			PartnerLiquidityPercentage: p.PartnerLiquidityPercentage,
			PartnerPermanentLockedLiquidityPercentage: p.PartnerPermanentLockedLiquidityPercentage,
			CreatorLiquidityPercentage:                p.CreatorLiquidityPercentage,
			CreatorPermanentLockedLiquidityPercentage: p.CreatorPermanentLockedLiquidityPercentage,
			MigrationQuoteThreshold:                   p.MigrationQuoteThreshold,
			SqrtStartPrice:                            p.SqrtStartPrice,
			LockedVesting:                             p.LockedVesting,
			MigrationFeeOption:                        p.MigrationFeeOption,
			TokenSupply:                               p.TokenSupply,
			CreatorTradingFeePercentage:               p.CreatorTradingFeePercentage,
			TokenUpdateAuthority:                      p.TokenUpdateAuthority,
			MigrationFee:                              p.MigrationFee,
			MigratedPoolFee:                           p.MigratedPoolFee,
			PoolCreationFee:                           p.PoolCreationFee,
			PartnerLiquidityVestingInfo:               p.PartnerLiquidityVestingInfo,
			CreatorLiquidityVestingInfo:               p.CreatorLiquidityVestingInfo,
			MigratedPoolBaseFeeMode:                   p.MigratedPoolBaseFeeMode,
			MigratedPoolMarketCapFeeSchedulerParams:   p.MigratedPoolMarketCapFeeSchedulerParams,
			EnableFirstSwapWithMinFee:                 p.EnableFirstSwapWithMinFee,
			CompoundingFeeBps:                         p.CompoundingFeeBps,
			Padding:                                   p.Padding,
			Curve:                                     p.Curve,
		},
		TransferFeeParameters: transferFee,
	}
	body, err := bin.MarshalBorsh(args)
	if err != nil {
		return nil, fmt.Errorf("dbc client: encode create_config2 args: %w", err)
	}
	return append(append([]byte{}, dbc.CreateConfig2Discriminator...), body...), nil
}
