package stellar_test

import (
	"fmt"

	"github.com/soroworks/soroprobe/internal/stellar"
)

func ExampleBuildInvocationTx() {
	contract, err := stellar.ParseContractID("CCLV77FYLRJMBGTILTKVIM76SI6JY56H7KTT47HE26UF4F265UYRDSR4")
	if err != nil {
		fmt.Println("error:", err)
		return
	}

	envelope, err := stellar.BuildInvocationTx(stellar.InvocationParams{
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
