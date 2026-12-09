package auth

import "testing"

func TestAccountRankIncludesPlus(t *testing.T) {
	free := Account{Tier: "free-tier"}
	plus := Account{PaidTier: "g1-plus-tier"}
	pro := Account{PaidTier: "g1-pro-tier"}
	ultra := Account{PaidTier: "g1-ultra-tier"}

	if !(free.Rank() < plus.Rank() && plus.Rank() < pro.Rank() && pro.Rank() < ultra.Rank()) {
		t.Fatalf("期望 Free(%d) < Plus(%d) < Pro(%d) < Ultra(%d)", free.Rank(), plus.Rank(), pro.Rank(), ultra.Rank())
	}
}
