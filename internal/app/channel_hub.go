package app

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// ChannelGroup is a virtual folder. Files and recording history never move
// when channels are assigned to a group or the group is renamed.
type ChannelGroup struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ParentID string `json:"parent_id,omitempty"`
}

// ChannelView stores only presentation preferences. It has no effect on
// capture scheduling, recording, or the data the user may access.
type ChannelView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Query    string `json:"query"`
	GroupID  string `json:"group_id"` // ""=all, "ungrouped"=without folder
	State    string `json:"state"`
	Platform string `json:"platform"`
	Enabled  string `json:"enabled"`
	Sort     string `json:"sort"`
}

func validateHubName(name string) error {
	if name != strings.TrimSpace(name) || name == "" || len([]rune(name)) > 64 {
		return errors.New("название должно быть от 1 до 64 символов без пробелов по краям")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("управляющие символы запрещены")
		}
	}
	return nil
}

func hasChannelGroup(groups []ChannelGroup, id string) bool {
	if id == "" {
		return true
	}
	for _, g := range groups {
		if g.ID == id {
			return true
		}
	}
	return false
}
func validateChannelGroupID(groups []ChannelGroup, id string) error {
	if !hasChannelGroup(groups, id) {
		return errors.New("папка не найдена")
	}
	return nil
}

func groupDepth(groups []ChannelGroup, id string) (int, error) {
	depth := 0
	visited := map[string]bool{}
	for id != "" {
		if visited[id] {
			return 0, errors.New("обнаружен цикл вложенности")
		}
		visited[id] = true
		found := false
		for _, g := range groups {
			if g.ID == id {
				id = g.ParentID
				found = true
				break
			}
		}
		if !found {
			return 0, errors.New("родительская папка не найдена")
		}
		depth++
		if depth > 6 {
			return 0, errors.New("максимальная вложенность папок — 6 уровней")
		}
	}
	return depth, nil
}

func validateGroupTree(groups []ChannelGroup) error {
	if len(groups) > 100 {
		return errors.New("максимум 100 папок")
	}
	for _, g := range groups {
		if err := validateHubName(g.Name); err != nil {
			return err
		}
		if g.ParentID == g.ID || g.ID == "" {
			return errors.New("некорректный ID папки")
		}
		if _, err := groupDepth(groups, g.ID); err != nil {
			return err
		}
		for _, other := range groups {
			if g.ID != other.ID && g.ParentID == other.ParentID && strings.EqualFold(g.Name, other.Name) {
				return fmt.Errorf("папка «%s» уже есть на этом уровне", g.Name)
			}
		}
	}
	return nil
}

func (s *Store) createChannelGroup(name, parent string) (ChannelGroup, error) {
	g := ChannelGroup{ID: newID(), Name: strings.TrimSpace(name), ParentID: parent}
	err := s.change(func(d *DiskState) error {
		d.Groups = append(d.Groups, g)
		return validateGroupTree(d.Groups)
	})
	return g, err
}
func (s *Store) updateChannelGroup(id, name, parent string) (ChannelGroup, error) {
	var updated ChannelGroup
	err := s.change(func(d *DiskState) error {
		for i := range d.Groups {
			if d.Groups[i].ID == id {
				d.Groups[i].Name = strings.TrimSpace(name)
				d.Groups[i].ParentID = parent
				if err := validateGroupTree(d.Groups); err != nil {
					return err
				}
				updated = d.Groups[i]
				return nil
			}
		}
		return errors.New("папка не найдена")
	})
	return updated, err
}
func (s *Store) deleteChannelGroup(id string) error {
	return s.change(func(d *DiskState) error {
		for _, ch := range d.Channels {
			if ch.GroupID == id {
				return errors.New("сначала переместите каналы из папки")
			}
		}
		for _, g := range d.Groups {
			if g.ParentID == id {
				return errors.New("сначала удалите или переместите вложенные папки")
			}
		}
		for _, v := range d.Views {
			if v.GroupID == id {
				return errors.New("папка используется сохранённым представлением")
			}
		}
		for i, g := range d.Groups {
			if g.ID == id {
				d.Groups = append(d.Groups[:i], d.Groups[i+1:]...)
				return nil
			}
		}
		return errors.New("папка не найдена")
	})
}

func validateChannelView(v ChannelView, groups []ChannelGroup) error {
	if err := validateHubName(v.Name); err != nil {
		return err
	}
	if len([]rune(v.Query)) > 160 {
		return errors.New("поисковый запрос слишком длинный")
	}
	if v.GroupID != "" && v.GroupID != "ungrouped" && !hasChannelGroup(groups, v.GroupID) {
		return errors.New("папка для представления не найдена")
	}
	valid := func(s string, options ...string) bool {
		for _, x := range options {
			if s == x {
				return true
			}
		}
		return false
	}
	if !valid(v.State, "all", "recording", "queued", "offline", "error", "paused") ||
		!valid(v.Platform, "all", "twitch", "kick", "youtube", "hls", "other") ||
		!valid(v.Enabled, "all", "enabled", "disabled") ||
		!valid(v.Sort, "name", "status", "priority", "platform") {
		return errors.New("некорректный фильтр представления")
	}
	return nil
}
func (s *Store) createChannelView(view ChannelView) (ChannelView, error) {
	view.ID = newID()
	view.Name = strings.TrimSpace(view.Name)
	err := s.change(func(d *DiskState) error {
		if len(d.Views) >= 100 {
			return errors.New("максимум 100 представлений")
		}
		if err := validateChannelView(view, d.Groups); err != nil {
			return err
		}
		for _, v := range d.Views {
			if strings.EqualFold(v.Name, view.Name) {
				return errors.New("представление с таким названием уже есть")
			}
		}
		d.Views = append(d.Views, view)
		return nil
	})
	return view, err
}
func (s *Store) deleteChannelView(id string) error {
	return s.change(func(d *DiskState) error {
		for i, v := range d.Views {
			if v.ID == id {
				d.Views = append(d.Views[:i], d.Views[i+1:]...)
				return nil
			}
		}
		return errors.New("представление не найдено")
	})
}

// bulkChannels validates all IDs and the destination before changing any
// channel. This makes enable, disable and move atomic in state.json.
func (s *Store) bulkChannels(ids []string, action, groupID string) (int, error) {
	if len(ids) == 0 || len(ids) > 200 {
		return 0, errors.New("выберите от 1 до 200 каналов")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return 0, errors.New("список каналов содержит пустые или повторяющиеся ID")
		}
		seen[id] = true
	}
	if action != "enable" && action != "disable" && action != "move" {
		return 0, errors.New("неизвестное массовое действие")
	}
	err := s.change(func(d *DiskState) error {
		if action == "move" {
			if err := validateChannelGroupID(d.Groups, groupID); err != nil {
				return err
			}
		}
		found := 0
		for _, ch := range d.Channels {
			if seen[ch.ID] {
				found++
			}
		}
		if found != len(ids) {
			return errors.New("один или несколько каналов не найдены; изменения не применены")
		}
		for i := range d.Channels {
			if !seen[d.Channels[i].ID] {
				continue
			}
			switch action {
			case "enable":
				d.Channels[i].Enabled = true
			case "disable":
				d.Channels[i].Enabled = false
			case "move":
				d.Channels[i].GroupID = groupID
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}
