package capturing

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"harness/internal/capture"
)

type routeFolderChange struct {
	Folder string
	Before []routeFile
	After  []routeFile
	Tables []routeTableChange
}

func routeFolderChanges(before, after *routeDelivery) ([]routeFolderChange, error) {
	var changes []routeFolderChange
	if after != nil && after.Folder != "" {
		var previous []routeTable
		change := routeFolderChange{Folder: after.Folder, After: after.Files}
		if before != nil && before.Folder == after.Folder {
			previous, change.Before = before.Tables, before.Files
		}
		var err error
		change.Tables, err = routeTableEdits(previous, after.Tables)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	if before != nil && before.Folder != "" && (after == nil || before.Folder != after.Folder) {
		tables, err := routeTableEdits(before.Tables, nil)
		if err != nil {
			return nil, err
		}
		changes = append(changes, routeFolderChange{Folder: before.Folder, Before: before.Files, Tables: tables})
	}
	return changes, nil
}

func (c *Captures) checkRouteFolderChange(change routeFolderChange, id string) error {
	if err := c.checkMutationFolder(change.Folder); err != nil {
		return err
	}
	for _, page := range change.Before {
		if err := verifyRoutePage(change.Folder, page, false); err != nil {
			return err
		}
	}
	for _, page := range change.After {
		if slices.Contains(change.Before, page) {
			continue
		}
		if !capture.ValidName(page.Name) {
			return errors.New("the saved page name is invalid")
		}
		if _, err := os.Lstat(filepath.Join(change.Folder, page.Name)); !os.IsNotExist(err) {
			return fmt.Errorf("the destination already holds %s", page.Name)
		}
	}
	for _, table := range change.Tables {
		if err := editRouteCSV(change.Folder, table, id, true); err != nil {
			return err
		}
	}
	return nil
}

func (c *Captures) applyRouteFolderChange(source string, change routeFolderChange, id string, rollback bool) error {
	if err := c.checkMutationFolder(change.Folder); err != nil {
		return err
	}
	for _, page := range change.After {
		if !capture.ValidName(page.Name) {
			return errors.New("the saved page name is invalid")
		}
		if err := copyRouteImage(source, page, change.Folder); err != nil {
			return err
		}
	}
	for _, table := range change.Tables {
		if rollback && len(table.After) == 0 && capture.ValidName(table.Name) {
			if _, err := os.Lstat(filepath.Join(change.Folder, table.Name)); os.IsNotExist(err) {
				continue
			}
		}
		if err := editRouteCSV(change.Folder, table, id, false); err != nil {
			return err
		}
	}
	for _, page := range change.Before {
		if slices.Contains(change.After, page) {
			continue
		}
		if err := verifyRoutePage(change.Folder, page, true); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(change.Folder, page.Name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (c *Captures) checkMutationFolder(folder string) error {
	if root := c.deps().OperatorRoot; root != "" {
		realRoot, rootErr := filepath.EvalSymlinks(root)
		realFolder, folderErr := filepath.EvalSymlinks(folder)
		if rootErr == nil && folderErr == nil {
			relative, err := filepath.Rel(realRoot, realFolder)
			original, sameErr := filepath.Rel(folder, realFolder)
			parent, leaf := filepath.Split(relative)
			if err == nil && sameErr == nil && original == "." && strings.EqualFold(filepath.Clean(parent), "Captures") && capture.ValidName(leaf) && !capture.ValidID(leaf) {
				return nil
			}
		}
	}
	resolved, refusal := c.routeFolder(folder)
	if refusal != "" {
		return errors.New(refusal)
	}
	if relative, err := filepath.Rel(folder, resolved); err != nil || relative != "." {
		return errors.New("the destination folder points somewhere different")
	}
	return nil
}

func verifyRoutePage(folder string, page routeFile, allowAbsent bool) error {
	if !capture.ValidName(page.Name) || !capture.ValidName(page.Image.Name) {
		return errors.New("the saved page name is invalid")
	}
	path := filepath.Join(folder, page.Name)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && allowAbsent {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != page.Image.Bytes {
		return fmt.Errorf("%s was moved, renamed or changed", page.Name)
	}
	digest, err := fileSHA256(path)
	if err != nil || digest != page.Image.SHA256 {
		return fmt.Errorf("%s was moved, renamed or changed", page.Name)
	}
	return nil
}
