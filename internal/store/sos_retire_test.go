package store

import (
	"encoding/hex"
	"slices"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
)

// retireSOSAt moves the end of the #sos integration for one test.
func retireSOSAt(t *testing.T, at time.Time) {
	t.Helper()
	was := SOSRetireAt
	SOSRetireAt = at
	t.Cleanup(func() { SOSRetireAt = was; RegisterSOSChannel() })
}

func TestSOSRetireDate(t *testing.T) {
	pacific, err := time.LoadLocation("America/Vancouver")
	if err != nil {
		t.Skip("no tz data")
	}
	if got := SOSRetireAt.In(pacific).Format("2006-01-02 15:04"); got != "2027-01-31 23:59" {
		t.Fatalf("SOSRetireAt = %s, want 2027-01-31 23:59 Pacific", got)
	}
	if got := SOSRetireAt.Add(SOSPurgeAfter).In(pacific).Format("2006-01-02"); got != "2027-03-17" {
		t.Fatalf("purge = %s", got)
	}
}

// Before the end nothing changes; after it the switch is off for good, #sos
// is neither decoded nor listed (not even as removed, and can't be restored),
// and 45 days later its stored data goes.
func TestSOSRetirement(t *testing.T) {
	RegisterSOSChannel()
	st := testStore(t)
	retireSOSAt(t, time.Now().Add(time.Hour))
	enableEmergency(t, st)
	id := monitorUser(t, st, "m@x.ca")
	if err := st.SetSOSMonitor(id, true, "Radio"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSOSAlerts(id, true); err != nil {
		t.Fatal(err)
	}
	if err := st.ConfirmChannel(SOSChannel, hex.EncodeToString(meshcore.DeriveHashtagKey(SOSChannel))); err != nil {
		t.Fatal(err)
	}
	if !st.EmergencyEnabled() || SOSRetired(time.Now()) {
		t.Fatal("ended early")
	}

	now := time.Now()
	retireSOSAt(t, now.Add(-time.Minute))
	if st.EmergencyEnabled() {
		t.Fatal("still on after the end")
	}
	if err := st.SetEmergencyEnabled(true, 0, now); err != ErrSOSRetired {
		t.Fatalf("switch on after the end: %v", err)
	}
	RegisterSOSChannel() // a restart after the end: no-op
	if err := st.RetireSOS(now); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireSOS(now); err != nil { // idempotent
		t.Fatal(err)
	}
	if slices.Contains(meshcore.RegisteredChannelNames(), SOSChannel) {
		t.Fatal("#sos still decoded")
	}
	chans, _, _ := st.CachedConfirmedChannels()
	for _, c := range chans {
		if c.Name == SOSChannel {
			t.Fatal("#sos still confirmed")
		}
	}
	if rm, err := st.RemovedChannels(); err != nil || len(rm) != 0 {
		t.Fatalf("removed list = %v %v", rm, err)
	}
	if err := st.RestoreChannel(SOSChannel); err == nil {
		t.Fatal("restored #sos")
	}
	if err := st.ConfirmChannel(SOSChannel, "00"); err != nil || len(firstConfirmed(st)) != 0 {
		t.Fatalf("rediscovered: %v", err)
	}
	// Kept, unused, until the purge.
	if u, _, _ := st.GetUserByID(id); !u.SOSAlerts || !u.SOSMonitor {
		t.Fatalf("settings dropped early: %+v", u)
	}
	if SOSPurgeDue(now) {
		t.Fatal("purge due at once")
	}
	retireSOSAt(t, now.Add(-SOSPurgeAfter-time.Minute))
	if !SOSPurgeDue(time.Now()) {
		t.Fatal("purge not due")
	}
	if n, err := st.PurgeSOSData(); err != nil || n != 1 {
		t.Fatalf("purge = %d %v", n, err)
	}
	if n, err := st.PurgeSOSData(); err != nil || n != 0 {
		t.Fatalf("second purge = %d %v", n, err)
	}
	u, _, _ := st.GetUserByID(id)
	if u.SOSAlerts || u.SOSMonitor || u.SOSMonitorName != "" || u.SOSAlertsAt != "" {
		t.Fatalf("after purge: %+v", u)
	}
	var n int
	st.db.QueryRow(`SELECT (SELECT COUNT(*) FROM sos_alert_changes) + (SELECT COUNT(*) FROM site_settings WHERE key = 'emergency')`).Scan(&n)
	if n != 0 || len(st.SOSMonitors()) != 0 {
		t.Fatalf("left behind: %d rows, monitors %v", n, st.SOSMonitors())
	}
}

func firstConfirmed(st *Store) []ChannelCandidate {
	chans, _, _ := st.CachedConfirmedChannels()
	var out []ChannelCandidate
	for _, c := range chans {
		if c.Name == SOSChannel {
			out = append(out, c)
		}
	}
	return out
}
