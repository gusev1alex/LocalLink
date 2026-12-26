package main

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestVDDHardwareIDs(t *testing.T) {
	for _, tc := range []struct {
		list           string
		match, invalid bool
	}{
		{vddDeviceID + "\x00\x00", true, false},
		{"other\x00ROOT\\MTTVDD\x00\x00", true, false},
		{"ROOT\\MTTVDD-AUDIO\x00\x00", false, false},
		{"PCI\\MttVDD\x00\x00", false, false},
		{"MttVDD\x00\x00", false, true},
		{"", false, true},
		{vddDeviceID + "\x00", false, true},
		{"other\x00\x00" + vddDeviceID + "\x00\x00", false, true},
	} {
		match, err := vddHardwareIDs(utf16.Encode([]rune(tc.list)))
		if match != tc.match || (err != nil) != tc.invalid {
			t.Errorf("%q: match=%t, err=%v", tc.list, match, err)
		}
	}
}

// No test calls SetupAPI, starts an elevated program or installs a driver.
type fakeVDDSession struct {
	calls               []string
	failed              map[string]error
	restart             string
	initial, after      []string
	registered, removed bool
}

func (s *fakeVDDSession) invoke(step string) error {
	s.calls = append(s.calls, step)
	return s.failed[step]
}
func (s *fakeVDDSession) matches() ([]string, error) {
	if !s.registered {
		return s.initial, s.invoke("initial")
	}
	return s.after, s.invoke("recheck")
}
func (s *fakeVDDSession) register() error {
	err := s.invoke("register")
	s.registered = err == nil
	return err
}
func (s *fakeVDDSession) createdID() (string, error) {
	return `ROOT\MTTVDD\0000`, s.invoke("id")
}
func (s *fakeVDDSession) restartNeeded() (bool, error) {
	step := "registerFlags"
	if s.removed {
		step = "removeFlags"
	}
	return s.restart == step, s.invoke(step)
}
func (s *fakeVDDSession) update() (bool, error) {
	return s.restart == "update", s.invoke("update")
}
func (s *fakeVDDSession) removeCreated() error {
	err := s.invoke("remove")
	s.removed = err == nil
	return err
}

func TestVDDDeviceHandoff(t *testing.T) {
	const staged = "initial register registerFlags id recheck"
	const installed = staged + " update"
	const rollback = " remove removeFlags"
	own := []string{`Root\MttVDD\0000`}
	other := []string{`Root\MttVDD\0001`}
	denied, undo := errors.New("cancelled"), errors.New("rollback failure")
	for _, tc := range []struct {
		name                     string
		initial, after           []string
		fail, undoFail, rebootAt string
		want                     string
	}{
		{"ok", nil, own, "", "", "", installed},
		{"restart", nil, own, "", "", "registerFlags", installed},
		{"restartAfterUpdate", nil, own, "", "", "update", installed},
		{"alreadyPresent", other, nil, "", "", "", "initial"},
		{"readFailed", nil, nil, "initial", "", "", "initial"},
		{"registerRefused", nil, nil, "register", "", "", "initial register"},
		{"readFlagsFailed", nil, nil, "registerFlags", "", "", "initial register registerFlags" + rollback},
		{"readIDFailed", nil, own, "id", "", "", "initial register registerFlags id" + rollback},
		{"recheckFailed", nil, own, "recheck", "", "", staged + rollback},
		{"missing", nil, nil, "", "", "", staged + rollback},
		{"raced", nil, other, "", "", "", staged + rollback},
		{"duplicate", nil, []string{own[0], other[0]}, "", "", "", staged + rollback},
		{"publisherDeclined", nil, own, "update", "", "", installed + rollback},
		{"restartAfterCancel", nil, own, "update", "", "removeFlags", installed + rollback},
		{"removeFailed", nil, own, "update", "remove", "", installed + " remove"},
		{"removeFlagsFailed", nil, own, "update", "removeFlags", "registerFlags", installed + rollback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &fakeVDDSession{initial: tc.initial, after: tc.after, failed: map[string]error{tc.fail: denied, tc.undoFail: undo}, restart: tc.rebootAt}
			reboot, err := registerAndInstallVDD(s)
			if seen := strings.Join(s.calls, " "); seen != tc.want {
				t.Fatalf("got %q, want %q", seen, tc.want)
			}
			if (err == nil) != (tc.want == installed) || reboot != (tc.rebootAt != "") ||
				errors.Is(err, denied) != (tc.fail != "") || errors.Is(err, undo) != (tc.undoFail != "") {
				t.Fatalf("restart=%t, error=%v", reboot, err)
			}
		})
	}
}
