package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const linkStatePrefix = "link:"

// targetSkills maps each destination directory to its managed skill digests.
type targetSkills map[string]map[string]string

type itemSource struct {
	source string
	mode   string
}

type itemSources map[string]itemSource

type plannedItem struct {
	itemSource // Empty when an item is no longer selected.
	oldDigest  string
	managed    bool
}

type itemPlanner struct {
	root     *os.Root
	rootPath string
	scope    digestScope
	tx       *transaction // Nil for a preview.
}

func (tx *transaction) planner(scope digestScope) itemPlanner {
	return itemPlanner{root: tx.root, rootPath: tx.root.Name(), scope: scope, tx: tx}
}

type itemAction struct {
	path string
	verb string
}

// All previous items in one target are direct children of the same directory.
type managedPaths struct {
	directory string
	first     string
	byName    map[string]string
}

func (m managedPaths) overlap(path string) string {
	if m.first == "" {
		return ""
	}
	relative, err := filepath.Rel(m.directory, strings.ToLower(path))
	if err != nil {
		return ""
	}
	if relative != "." && filepath.IsLocal(relative) {
		name, _, _ := strings.Cut(filepath.ToSlash(relative), "/")
		return m.byName[name]
	}
	if pathContains(path, m.directory) {
		return m.first
	}
	return ""
}

type managedTargetList []managedPaths

// Report the same conflict regardless of map iteration order.
func firstConflict(a, b string) string {
	if a == "" || (b != "" && b < a) {
		return b
	}
	return a
}

func (list managedTargetList) overlap(path string) string {
	var best string
	for _, m := range list {
		best = firstConflict(best, m.overlap(path))
	}
	return best
}

// Start with removals for every previously managed item. Selected skills
// will be added to the plan or replace a removal at the same path.
func (previous targetSkills) removalPlan(root string) (map[string]plannedItem, managedTargetList) {
	plan := make(map[string]plannedItem)
	old := make(managedTargetList, 0, len(previous))
	for target, managed := range previous {
		m := managedPaths{
			directory: strings.ToLower(filepath.Join(root, target)),
			byName:    make(map[string]string, len(managed)),
		}
		for name, digest := range managed {
			path := filepath.Join(target, name)
			plan[path] = plannedItem{oldDigest: digest, managed: true}
			m.byName[strings.ToLower(name)] = path
			m.first = firstConflict(m.first, path)
		}
		old = append(old, m)
	}
	return plan, old
}

func (p itemPlanner) prepare(previous targetSkills, targets []string, items itemSources) (targetSkills, []itemAction, error) {
	plan, old := previous.removalPlan(p.rootPath)
	outputs := slices.Concat(targets, []string{stateDirectory, overrideAgents})
	installed := make(targetSkills, len(targets))
	names := sortedKeys(items)
	for i, target := range targets {
		installed[target] = make(map[string]string, len(items))
		for _, name := range names {
			path, source := filepath.Join(target, name), items[name].source
			conflict := old.overlap(filepath.Join(p.rootPath, path))
			if conflict == path {
				conflict = "" // Updating the same managed item is allowed.
			}
			// Sources are shared by every target. Check them once.
			if i == 0 {
				if overlapsAnyPath(p.rootPath, source, outputs) {
					return nil, nil, fmt.Errorf("skill source overlaps generated files: %q", source)
				}
				conflict = firstConflict(conflict, old.overlap(source))
			}
			if conflict != "" {
				return nil, nil, fmt.Errorf("skill %q overlaps previous managed path %q", name, conflict)
			}
			item := plan[path]
			item.itemSource = items[name]
			plan[path] = item
		}

		targetInfo, err := p.inspect(target, false)
		if err != nil {
			return nil, nil, err
		}
		if targetInfo != nil && !targetInfo.IsDir() {
			return nil, nil, fmt.Errorf("target is not a directory: %q", target)
		}
	}

	var actions []itemAction
	for _, path := range sortedKeys(plan) {
		item := plan[path]
		digest, verb, err := p.prepareItem(path, item)
		if err != nil {
			return nil, nil, err
		}
		if item.source != "" {
			installed[filepath.Dir(path)][filepath.Base(path)] = digest
		}
		if verb != "" {
			actions = append(actions, itemAction{path, verb})
		}
	}
	return installed, actions, nil
}

func (p itemPlanner) prepareItem(path string, plan plannedItem) (string, string, error) {
	kind := "skill"
	if path == folderAgents || path == claudeFilename {
		kind = "instruction file"
	}
	oldLink, wasLink := strings.CutPrefix(plan.oldDigest, linkStatePrefix)
	// Worktree loads can replace or remove previously managed links in any mode.
	info, err := p.inspect(path, p.scope == digestWithPermissions && wasLink)
	if err != nil {
		return "", "", err
	}
	if info != nil && !plan.managed {
		return "", "", fmt.Errorf("%s destination is already in use: %q", kind, path)
	}

	item := change{Path: path, HadOld: info != nil, Scope: p.scope}
	var current string
	switch {
	case info == nil:
	case info.Mode()&os.ModeSymlink != 0:
		item.OldLink, err = p.root.Readlink(path)
		if err != nil {
			return "", "", err
		}
		if item.OldLink != oldLink {
			return "", "", fmt.Errorf("managed %s has local changes: %q", kind, path)
		}
		current = plan.oldDigest
	case p.scope == digestContents:
		sums, err := syncTargetTree.syncDigests(filepath.Join(p.rootPath, path))
		if err != nil {
			return "", "", err
		}
		current, item.oldDigest = sums.portable, sums.exact
		// Older manifests recorded the bytes before any checkout conversion.
		if plan.oldDigest == sums.exact || plan.oldDigest == sums.crlf {
			plan.oldDigest = current
		}
	default:
		current, err = itemDigest(filepath.Join(p.rootPath, path), p.scope)
		if err != nil {
			return "", "", err
		}
		item.oldDigest = current
	}
	digest, err := p.prepareReplacement(&item, plan.itemSource, current)
	if err != nil {
		return "", "", err
	}
	if current == digest {
		return digest, "", nil
	}
	if item.HadOld && current != plan.oldDigest {
		return "", "", fmt.Errorf("managed %s has local changes: %q", kind, path)
	}
	if p.tx != nil {
		p.tx.changes = append(p.tx.changes, item)
	}
	switch {
	case plan.source == "":
		return "", "Remove", nil
	case item.HadOld:
		return digest, "Update", nil
	default:
		return digest, "Add", nil
	}
}

func (p itemPlanner) prepareReplacement(item *change, input itemSource, current string) (string, error) {
	source := input.source
	if source == "" {
		return "", nil
	}
	if input.mode == skillModeLink {
		return p.prepareLink(item, source, current)
	}
	// For sync, copying does not affect the digest. Selected worktree skills
	// include permissions, which may change when the staging files are created.
	view := fullTree
	if p.scope == digestContents {
		view = syncSourceTree
		if p.tx == nil || item.HadOld {
			sums, err := view.syncDigests(source)
			if err != nil || p.tx == nil || sums.portable == current {
				return sums.portable, err
			}
		}
	}
	item.Stage = p.tx.stagePath()
	staged := filepath.Join(p.rootPath, item.Stage)
	if err := view.copy(source, staged); err != nil {
		return "", err
	}
	if p.scope == digestContents {
		sums, err := syncTargetTree.syncDigests(staged)
		item.NewDigest = sums.exact
		return sums.portable, err
	}
	digest, err := itemDigest(staged, p.scope)
	item.NewDigest = digest
	return digest, err
}

func (p itemPlanner) prepareLink(item *change, source, current string) (string, error) {
	if err := fullTree.walk(source, nil); err != nil {
		return "", err
	}
	if digest := linkStatePrefix + source; digest == current {
		return digest, nil
	}
	item.Stage = p.tx.stagePath()
	var err error
	if runtime.GOOS == "windows" {
		// os.Root.Symlink cannot infer the type of an absolute Windows target.
		err = os.Symlink(source, filepath.Join(p.rootPath, item.Stage))
	} else {
		err = p.root.Symlink(source, item.Stage)
	}
	if err != nil {
		return "", fmt.Errorf("link %q (set mode = %q to copy): %w", item.Path, skillModeCopy, err)
	}
	item.NewLink, err = p.root.Readlink(item.Stage)
	if err != nil {
		return "", err
	}
	return linkStatePrefix + item.NewLink, nil
}

func (p itemPlanner) inspect(path string, allowLeafLink bool) (fs.FileInfo, error) {
	if p.root == nil {
		// A preview can plan for a destination that does not exist yet.
		return nil, nil
	}
	return inspectItemPath(p.root, path, allowLeafLink)
}
