package main

import (
	"locallink/internal/presence"
	"locallink/internal/transfer"
)

func syncBootStatus(p *hostPreferences) {
	var keys []string
	if w.dev != nil && p != nil && p.Active() && !w.hostPaused {
		for _, d := range w.dev.Devices() {
			if p.Owner != nil && p.Owner.Pin == d.Pin {
				if p.Home && p.VerifiedOwner(w.dev) && (p.OwnerRights == nil || *p.OwnerRights != 0) {
					keys = append(keys, w.dev.BootKey(d.Pin))
				}
				continue
			}
			for _, g := range p.Devices {
				if g.Pin == d.Pin && g.Rights != 0 && accessHost(g.Host) == accessHost(d.Host) {
					keys = append(keys, w.dev.BootKey(d.Pin))
				}
			}
		}
	}
	if err := transfer.CheckLocalPath(presence.Folder); err != nil {
		logLine("Служба статуса: " + err.Error())
		return
	}
	if err := presence.SaveGrants(keys); err != nil {
		logLine("Не удалось обновить права службы статуса. Останови LocalLinkBoot через Windows: " + err.Error())
	}
}
