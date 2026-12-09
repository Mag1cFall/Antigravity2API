package app

import "testing"

func TestVerifyURLRestrictedAgeFallback(t *testing.T) {
	if got := verifyURL(`upstream 403: [{"reasonCode":"RESTRICTED_AGE","reasonMessage":"Age verification required"}]`); got != ageVerifyURL {
		t.Fatalf("期望兜底到 %q，实际 %q", ageVerifyURL, got)
	}
	explicit := `upstream 403: {"reasonCode":"RESTRICTED_AGE","validationUrl":"https://accounts.google.com/v3/signin"}`
	if got := verifyURL(explicit); got != "https://accounts.google.com/v3/signin" {
		t.Fatalf("有上游链接时应优先返回上游链接，实际 %q", got)
	}
	if got := verifyURL("ordinary upstream error"); got != "" {
		t.Fatalf("普通错误不应返回验证链接，实际 %q", got)
	}
}
