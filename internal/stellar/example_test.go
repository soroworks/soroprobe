package stellar_test

import (
	"fmt"

	"github.com/stellar/go-stellar-sdk/xdr"

	"github.com/soroworks/soroprobe/internal/stellar"
)

// ExampleInstanceKey builds the ledger key for a contract's instance entry,
// which is the persistent ContractData entry keyed by
// ScvLedgerKeyContractInstance.
func ExampleInstanceKey() {
	contract, err := stellar.ParseContractID("CDLZFC3SYJYDZT7K67VZ75HPJVIEUVNIXF47ZG2FB2RMQQVU2HHGCYSC")
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	key := stellar.InstanceKey(contract)
	fmt.Println(key.Type)
	fmt.Println(key.ContractData.Key.Type)
	fmt.Println(key.ContractData.Durability)
	// Output:
	// LedgerEntryTypeContractData
	// ScValTypeScvLedgerKeyContractInstance
	// ContractDataDurabilityPersistent
}

// ExampleCodeKey builds the ledger key for a Wasm code entry using its SHA-256 hash.
func ExampleCodeKey() {
	var hash xdr.Hash
	copy(hash[:], []byte("0123456789abcdef0123456789abcdef"))

	key := stellar.CodeKey(hash)
	fmt.Println(key.Type)
	fmt.Println(key.ContractCode != nil)
	// Output:
	// LedgerEntryTypeContractCode
	// true
}

// ExampleBuildExtendFootprintTx builds an unsigned envelope that extends a
// contract instance's TTL, then decodes it to show what it holds.
func ExampleBuildExtendFootprintTx() {
	contract, err := stellar.ParseContractID("CDLZFC3SYJYDZT7K67VZ75HPJVIEUVNIXF47ZG2FB2RMQQVU2HHGCYSC")
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	envelope, err := stellar.BuildExtendFootprintTx(stellar.ExtendParams{
		SourceAccount: "GAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAWHF",
		Key:           stellar.InstanceKey(contract),
		ExtendTo:      100_000,
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	var tx xdr.TransactionEnvelope
	if err := xdr.SafeUnmarshalBase64(envelope, &tx); err != nil {
		fmt.Println("error:", err)
		return
	}
	op := tx.Operations()[0].Body
	footprint := tx.V1.Tx.Ext.SorobanData.Resources.Footprint
	fmt.Println(op.Type)
	fmt.Println("extend to:", op.ExtendFootprintTtlOp.ExtendTo)
	fmt.Println("read-only entries:", len(footprint.ReadOnly))
	fmt.Println("read-write entries:", len(footprint.ReadWrite))
	// Output:
	// OperationTypeExtendFootprintTtl
	// extend to: 100000
	// read-only entries: 1
	// read-write entries: 0
}

// ExampleDataKey builds the ledger key for a contract data entry.
func ExampleDataKey() {
	contract, err := stellar.ParseContractID("CDLZFC3SYJYDZT7K67VZ75HPJVIEUVNIXF47ZG2FB2RMQQVU2HHGCYSC")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	val := xdr.ScVal{Type: xdr.ScValTypeScvVoid}
	key := stellar.DataKey(contract, val, xdr.ContractDataDurabilityPersistent)
	fmt.Println(key.Type)
	// Output:
	// LedgerEntryTypeContractData
}

// ExampleEncodeKey encodes a contract's instance ledger key to its base64 XDR form.
func ExampleEncodeKey() {
	contract, err := stellar.ParseContractID("CDLZFC3SYJYDZT7K67VZ75HPJVIEUVNIXF47ZG2FB2RMQQVU2HHGCYSC")
	if err != nil {
		panic(err)
	}
	encoded, err := stellar.EncodeKey(stellar.InstanceKey(contract))
	if err != nil {
		panic(err)
	}
	fmt.Println(len(encoded) > 0)
	// Output: true
}
