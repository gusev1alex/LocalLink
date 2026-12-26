package transfer

import "errors"

// Queues can only be restored for the same certificate. A restart never sends
// an old selection without showing it to the local user first.
func (d *Device) SavePending(pin string, paths []string) error {
	if !d.hasPin(pin) {
		return errors.New("пара удалена")
	}
	for _, p := range paths {
		if err := CheckLocalPath(p); err != nil {
			return err
		}
	}
	return d.writeSetting(pin, "pending", paths)
}
func (d *Device) PendingPaths(pin string) []string {
	var paths []string
	if !d.hasPin(pin) || d.readSetting(pin, "pending", &paths) != nil {
		return nil
	}
	for _, p := range paths {
		if CheckLocalPath(p) != nil {
			return nil
		}
	}
	return paths
}
