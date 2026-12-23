package stellar

import (
	"fmt"

	"github.com/stellar/go-stellar-sdk/xdr"
)

func ExampleDecodeEntryData() {
	var entry xdr.LedgerEntryData
	entry.Type = xdr.LedgerEntryTypeAccount
	account := xdr.AccountEntry{
		AccountId: xdr.MustAddress("GAAZI4TCR3TY5OJHCTJC2A4QSY6CJWJH5IAJTGKIN2ER7LBNVKOCCWN7"),
	}
	entry.Account = &account

	base64Str, err := xdr.MarshalBase64(entry)
	if err != nil {
		fmt.Println(err)
		return
	}

	decoded, err := DecodeEntryData(base64Str)
	if err != nil {
		fmt.Println(err)
		return
	}

	fmt.Println(decoded.Account.AccountId.Address())
	// Output:
	// GAAZI4TCR3TY5OJHCTJC2A4QSY6CJWJH5IAJTGKIN2ER7LBNVKOCCWN7
}
