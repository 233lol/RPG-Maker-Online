package errmsg

import (
	"strings"
	"testing"
)

func TestLocalizeCatalogLookup(t *testing.T) {
	code, en := Localize("保存插件存储失败")
	if code == "" || !strings.HasPrefix(code, "E_") || en != "Failed to save plugin storage" {
		t.Fatalf("Localize() = %q, %q", code, en)
	}
	code2, en2 := Localize("保存失败：file1.rpgsave")
	if code2 == "" || !strings.HasPrefix(en2, "Save failed: ") || !strings.HasSuffix(en2, "file1.rpgsave") {
		t.Fatalf("prefix Localize() = %q, %q", code2, en2)
	}
	unknownCode, unknownEn := Localize("no such message")
	if unknownCode == "" || unknownEn != "" {
		t.Fatalf("unknown Localize() = %q, %q", unknownCode, unknownEn)
	}
	codeA := CodeFor("k")
	if codeA != CodeFor("k") || codeA == CodeFor("other") {
		t.Fatal("CodeFor should be deterministic and distinct")
	}
}
