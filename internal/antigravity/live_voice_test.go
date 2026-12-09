package antigravity

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// TestVoiceSetupMatchesOfficialBytes 验证带机器档案语言的 StreamVoice Setup 编码与官方 2.39.0 抓包逐字节一致
func TestVoiceSetupMatchesOfficialBytes(t *testing.T) {
	device := Device{OS: "windows", Arch: "amd64", Profile: &MachineProfile{Version: 1, Locale: "zh-CN"}}
	got := VoiceSetupMessage(VoiceSetup{
		Cascade:               "18f8309c-98c2-475a-ba3f-8042fab0c58e",
		Voice:                 "Fola",
		Rate:                  VoiceMicRate,
		PlanModel:             1532,
		RuntimeEnvironment:    VoiceRuntimeEnvironment(device),
		LanguageServerVersion: "2.39.0",
		Backend:               VoiceBackendLocal,
		Languages:             []string{VoiceLanguageHint(device.Locale())},
		CallID:                "VQJPKSQOOOVW3UFQ4BIBFPUKO6",
	})
	wantHex := "0a87010a84010a2431386638333039632d393863322d343735612d626133662d3830343266616230633538651204466f6c6118807d20fc0b30013a150a08656c656374726f6e2a0777696e646f777332004a06322e33392e3050016a11080310012a0b636d6e2d48616e732d434e7a1a56514a504b53514f4f4f565733554651344249424650554b4f36"
	want, err := hex.DecodeString(wantHex)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("VoiceSetupMessage mismatch:\n got=%x\nwant=%x", got, want)
	}
}
