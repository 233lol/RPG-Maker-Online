package app

import "testing"

func TestAppSettingReadThroughCacheInvalidatesOnWrite(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if got, err := st.GetAppSetting("missing_key"); err != nil || got != "" {
		t.Fatalf("unset setting = %q err=%v", got, err)
	}
	if err := st.SetAppSetting("hot_key", "v1"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetAppSetting("hot_key"); err != nil || got != "v1" {
		t.Fatalf("cached setting = %q err=%v", got, err)
	}
	// Direct DB edits are masked by the read-through cache; a write through the
	// Store invalidates it.
	if _, err := st.db.Exec(`UPDATE app_settings SET value='db' WHERE key='hot_key'`); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetAppSetting("hot_key"); got != "v1" {
		t.Fatalf("expected cached value v1, got %q", got)
	}
	if err := st.SetAppSetting("hot_key", "v2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetAppSetting("hot_key"); got != "v2" {
		t.Fatalf("setting after write = %q", got)
	}
}
