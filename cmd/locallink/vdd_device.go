package main

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

const vddDeviceID = `Root\MttVDD`

// HardwareIds is a UTF-16 MULTI_SZ. A friendly name, a partial ID or a
// compatible ID does not identify this driver. Do not duplicate legacy nodes.
func vddHardwareIDs(ids []uint16) (bool, error) {
	found, legacy := false, false
	start := 0
	for i, unit := range ids {
		if unit != 0 {
			continue
		}
		if i == start {
			for _, tail := range ids[i:] {
				if tail != 0 {
					return false, errors.New("повреждён список аппаратных ID в Windows")
				}
			}
			if legacy && !found {
				return false, errors.New("уже есть устройство MttVDD со старым ID. Проверь его в диспетчере устройств")
			}
			return found, nil
		}
		id := string(utf16.Decode(ids[start:i]))
		found = found || strings.EqualFold(id, vddDeviceID)
		legacy = legacy || strings.EqualFold(id, "MttVDD")
		start = i + 1
	}
	return false, errors.New("неполный список аппаратных ID в Windows")
}

// Each session owns a fresh device information set and exactly one new
// SP_DEVINFO_DATA. No existing instance can be passed to removeCreated.
type vddDeviceSession interface {
	matches() ([]string, error)
	register() error
	createdID() (string, error)
	restartNeeded() (bool, error)
	update() (bool, error)
	removeCreated() error
}

func registerAndInstallVDD(s vddDeviceSession) (restart bool, err error) {
	existing, err := s.matches()
	if err != nil {
		return false, err
	}
	if len(existing) != 0 {
		return false, errors.New("устройство Root\\MttVDD уже существует, возможно оно отключено. Проверь диспетчер устройств")
	}
	if err = s.register(); err != nil {
		return false, err
	}
	// Only a successful DIF_REGISTERDEVICE creates an owned node. Do not
	// remove other matches, the package in the driver store, or user files.
	defer func() {
		if err == nil {
			return
		}
		if rollbackErr := s.removeCreated(); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("не удалось удалить созданное устройство VDD: %w", rollbackErr))
			return
		}
		needed, flagErr := s.restartNeeded()
		restart = restart || needed
		err = errors.Join(err, flagErr)
	}()

	restart, err = s.restartNeeded()
	if err != nil {
		return restart, err
	}
	created, err := s.createdID()
	if err != nil {
		return restart, err
	}
	// UpdateDriverForPlugAndPlayDevices matches the entire machine by
	// hardware ID. Recheck immediately, including disabled/absent nodes.
	found, err := s.matches()
	if err != nil {
		return restart, err
	}
	if len(found) != 1 || created == "" || !strings.EqualFold(found[0], created) {
		return restart, errors.New("Windows не подтвердил единственное новое устройство Root\\MttVDD. Установка прервана")
	}
	needed, err := s.update()
	return restart || needed, err
}
