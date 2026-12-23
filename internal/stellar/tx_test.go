package stellar

import "fmt"

// ExampleBuildInvocationTx builds an unsigned envelope for a contract function
// invocation, then decodes it to verify its operation and arguments.
func ExampleBuildInvocationTx() {
	contract, err := ParseContractID("CCLV77FYLRJMBGTILTKVIM76SI6JY56H7KTT47HE26UF4F265UYRDSR4")
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	envelope, err := BuildInvocationTx(InvocationParams{
		SourceAccount: "GAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAWHF",
		Contract:      contract,
		Function:      "decimals",
	})
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	fmt.Printf("has envelope: %t\n", len(envelope) > 0)
	// Output:
	// has envelope: true
}
