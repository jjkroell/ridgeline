package store

import (
	"path/filepath"
	"testing"
)

func TestExpertTipsSetting(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "et.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.CreateUser("a@example.com", "x", "A")
	if err != nil {
		t.Fatal(err)
	}
	if u.ExpertTips {
		t.Fatal("new account has expert tooltips on; want off by default")
	}
	if err := st.SetExpertTips(u.ID, true); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetUserByID(u.ID)
	if err != nil || !ok || !got.ExpertTips {
		t.Fatalf("after SetExpertTips(true): %+v ok=%v err=%v", got.ExpertTips, ok, err)
	}
	list, err := st.ListUsers()
	if err != nil || len(list) != 1 || !list[0].ExpertTips {
		t.Fatalf("ListUsers lost the setting: %v %v", list, err)
	}
}
