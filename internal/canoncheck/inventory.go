package canoncheck

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

func mapping(m fields, key string) fields {
	child, _ := m[key].(fields)
	return child
}

func scalar(m fields, key string) string {
	s, _ := m[key].(string)
	return s
}

// InventoryEntry holds identity fields derived from the Ansible inventory.
type InventoryEntry struct {
	Kind, Site, Address string
	Names, Groups       []string
}

func ReadInventory(raw []byte) (map[string]InventoryEntry, error) {
	budget := 200_000
	root, err := parseYAML(raw, &budget)
	if err != nil {
		return nil, err
	}
	c := checker{entries: map[string]string{}}
	entries := c.inventory(root)
	if c.result.Invalid > 0 {
		return nil, fmt.Errorf("%s", c.result.Problems[0].Message)
	}
	return entries, nil
}

func (c *checker) inventory(root fields) map[string]InventoryEntry {
	entries := make(map[string]InventoryEntry)
	if root == nil {
		return nil
	}
	fail := func(message string, args ...any) { c.fail("inventory", inventoryFile, "", message, args...) }
	noInheritedIdentity := func(group fields, name string) {
		for _, key := range []string{"ctid", "ansible_host"} {
			if _, exists := mapping(group, "vars")[key]; exists {
				fail("%s in %s.vars must be declared on each host", key, name)
			}
		}
	}
	all := mapping(root, "all")
	sites := mapping(all, "children")
	if sites == nil {
		fail("all.children must be a mapping")
		return nil
	}
	noInheritedIdentity(all, "all")
	for key := range sites {
		if site, ok := mapping(mapping(sites, key), "vars")["site"].(string); ok {
			c.entries["site:"+site] = "site"
			entries["site:"+site] = InventoryEntry{Kind: "site", Site: "site:" + site, Names: []string{site}}
		}
	}
	primary := mapping(sites, "primary")
	groups := mapping(primary, "children")
	if groups == nil {
		fail("primary.children must be a mapping")
		return nil
	}
	noInheritedIdentity(primary, "primary")
	hosts := 0
	names := make(map[string]int)
	addresses := make(map[int]any)
	for _, groupName := range []string{"primary_proxmox", "primary_lxcs", "primary_lxcs_unmanaged"} {
		group := mapping(groups, groupName)
		if _, exists := group["children"]; exists {
			fail("%s has unsupported nested children", groupName)
		}
		noInheritedIdentity(group, groupName)
		members := mapping(group, "hosts")
		if members == nil {
			fail("%s.hosts must be a mapping", groupName)
		}
		for _, name := range slices.Sorted(maps.Keys(members)) {
			attrs := mapping(members, name)
			if attrs == nil {
				fail("%s in %s must map host attributes", name, groupName)
				continue
			}
			if groupName == "primary_proxmox" {
				c.entries["host:"+name] = "host"
				entries["host:"+name] = InventoryEntry{Kind: "host", Site: "site:primary",
					Address: scalar(attrs, "ansible_host"), Names: []string{name}}
				hosts++
				continue
			}
			id, err := strconv.ParseInt(strings.TrimSpace(scalar(attrs, "ctid")), 10, 32)
			if err != nil || id <= 0 {
				fail("%s in %s needs a positive integer ctid", name, groupName)
				continue
			}
			addr := attrs["ansible_host"]
			if _, ok := addr.(string); addr != nil && !ok {
				fail("%s in %s has a non-scalar ansible_host", name, groupName)
				continue
			}
			ctid := int(id)
			if earlier, ok := names[name]; ok && earlier != ctid {
				c.fail("conflicting-attributes", inventoryFile, "", "%s has ctids %d and %d", name, earlier, ctid)
				continue
			}
			names[name] = ctid
			if earlier, ok := addresses[ctid]; ok && earlier != addr {
				c.fail("conflicting-attributes", inventoryFile, "", "ctid %d has conflicting ansible_host values", ctid)
				continue
			}
			addresses[ctid] = addr
			key := fmt.Sprintf("ct:%d", ctid)
			c.entries[key] = "container"
			entry := entries[key]
			entry.Kind, entry.Site, entry.Address = "container", "site:primary", scalar(attrs, "ansible_host")
			if !slices.Contains(entry.Names, name) {
				entry.Names = append(entry.Names, name)
			}
			if !slices.Contains(entry.Groups, groupName) {
				entry.Groups = append(entry.Groups, groupName)
			}
			entries[key] = entry
		}
	}
	if len(addresses) > 0 && hosts != 1 {
		fail("expected one Primary Proxmox host for the containers, found %d", hosts)
	}
	if hosts > 0 && c.entries["site:primary"] == "" {
		c.fail("unresolved-link", inventoryFile, "", "Primary Proxmox hosts require site:primary")
	}
	return entries
}
