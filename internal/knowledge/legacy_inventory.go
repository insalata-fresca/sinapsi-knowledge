package knowledge

import (
	"errors"
	"io/fs"
	"maps"
	"strings"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/canoncheck"
)

const inventoryPath = "playbooks/inventory.yml"

func (ix *Index) loadLegacyInventory(src loadSources, warn func(string, ...any)) {
	ix.declared = maps.Clone(ix.byID)
	ix.declaredFromInventory = make(map[string]bool)
	ix.lxcAliases = make(map[string]string)
	raw, err := src.read(inventoryPath)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		warn("%s: %v", inventoryPath, err)
		return
	}
	declared, err := canoncheck.ReadInventory(raw)
	if err != nil {
		warn("%s: %v", inventoryPath, err)
		return
	}
	for id, e := range ix.declared {
		switch e.Kind {
		case "site", "host", "container":
			delete(ix.declared, id)
		case "procedure":
			if strings.HasSuffix(e.Path, ".md") {
				delete(ix.declared, id)
			}
		}
	}
	for id, record := range declared {
		e := Entry{ID: id, Kind: record.Kind}
		if hand := ix.byID[id]; hand != nil {
			e = *hand
		}
		e.Site, e.Address, e.Names, e.Groups = record.Site, record.Address, record.Names, record.Groups
		name := record.Names[0]
		if e.Kind == "site" {
			e.Names = nil
		}
		if e.Kind == "host" && ix.legacyHost == "" {
			ix.legacyHost = id
		}
		if e.Kind == "container" {
			ctid := strings.TrimPrefix(id, "ct:")
			for _, alias := range record.Names {
				ix.lxcAliases[strings.ToLower(alias)] = ctid
			}
			name = "CT" + ctid + "-" + name
		}
		if e.Title == "" {
			e.Title = name
		}
		ix.declared[id], ix.declaredFromInventory[id] = &e, true
	}
}
