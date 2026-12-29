package savepath

import "testing"

func TestValidSaveName(t *testing.T) {
	valid := []string{"file1.rpgsave", "sub/dir/file.rpgsave", "存档1.rpgsave"}
	for _, name := range valid {
		if !ValidSaveName(name) {
			t.Errorf("ValidSaveName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", "/abs.rpgsave", "dir/", "../x.rpgsave", "a/./b", `a\b`, "a//b", "a/b/c/d/e/f/g/h/i"}
	for _, name := range invalid {
		if ValidSaveName(name) {
			t.Errorf("ValidSaveName(%q) = true, want false", name)
		}
	}
}
