package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cusconf/cusconf/internal/profile"
)

func TestAddVIFLockdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ps := []profile.Profile{
		{ID: "plain"},
		{ID: "section", General: profile.General{Extra: map[string]string{"surge-mac": "[SSID Setting]\nSSID:Home suspend=true\n"}}},
		{ID: "compat", General: profile.General{Extra: map[string]string{"surge": "compatibility-mode = 5"}}},
		{ID: "off", General: profile.General{Extra: map[string]string{"surge-mac": "vif-lockdown = false"}}},
	}
	for i := range ps {
		st.PutProfile(&ps[i])
	}
	st.SetSetting("migration:surge-vif-lockdown", "") // pretend these profiles predate the migration
	st.Close()

	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	get := func(id string) string { p, _ := st.GetProfile(id); return p.General.Extra["surge-mac"] }
	if !strings.Contains(get("plain"), "vif-lockdown = true\n") {
		t.Errorf("plain: %q", get("plain"))
	}
	if sec := get("section"); !strings.HasPrefix(sec, "# VIF") || !strings.HasSuffix(sec, "[SSID Setting]\nSSID:Home suspend=true\n") {
		t.Errorf("section: line must come before the section: %q", sec)
	}
	if strings.Contains(get("compat"), "vif-lockdown") || get("off") != "vif-lockdown = false" {
		t.Error("profiles that set compatibility-mode or vif-lockdown must be left alone")
	}

	// Runs once: a removed line stays removed.
	p, _ := st.GetProfile("plain")
	p.General.Extra["surge-mac"] = ""
	st.PutProfile(p)
	st.Close()
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if get("plain") != "" {
		t.Error("migration ran twice")
	}
}
