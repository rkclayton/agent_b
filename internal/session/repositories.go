package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const repositoryLimit = 256

type Repository struct {
	Path    string   `json:"repo"`
	Name    string   `json:"name"`
	Missing bool     `json:"missing,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

type repositoryIndex struct {
	Repositories []Repository `json:"repos"`
}

func readRepositories(profile string) ([]Repository, error) {
	if profile == "" {
		return []Repository{}, nil
	}
	for _, path := range []string{filepath.Join(profile, "repos.json"), filepath.Join(profile, "plans", "repos.json")} {
		file, err := os.Open(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		const indexBytes = 2 << 20
		data, err := io.ReadAll(io.LimitReader(file, indexBytes+1))
		_ = file.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > indexBytes {
			return nil, fmt.Errorf("folder index is too large")
		}
		var index repositoryIndex
		if err = json.Unmarshal(data, &index); err != nil {
			return nil, err
		}
		values := make([]Repository, 0, min(len(index.Repositories), repositoryLimit))
		for _, entry := range index.Repositories {
			if !filepath.IsAbs(entry.Path) || len(values) == repositoryLimit {
				continue
			}
			entry.Path = filepath.Clean(entry.Path)
			entry.Name = filepath.Base(entry.Path)
			if len(entry.Aliases) > 8 {
				entry.Aliases = entry.Aliases[:8]
			}
			values = append(values, entry)
		}
		return values, nil
	}
	return []Repository{}, nil
}

func (r *Registry) Repositories() ([]Repository, error) {
	r.mu.Lock()
	profile := r.profileRoot
	r.mu.Unlock()
	return readRepositories(profile)
}

func (r *Registry) folderRegisteredLocked(path string) (bool, error) {
	if r.registeredFolders == nil {
		values, err := readRepositories(r.profileRoot)
		if err != nil {
			return false, err
		}
		r.registeredFolders = make(map[string]bool, len(values))
		for _, folder := range values {
			r.registeredFolders[strings.ToLower(folder.Path)] = true
		}
	}
	return r.registeredFolders[strings.ToLower(filepath.Clean(path))], nil
}

func (r *Registry) AddRepository(folder string) (Repository, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addRepositoryLocked(folder)
}

func (r *Registry) addRepositoryLocked(folder string) (Repository, error) {
	if !filepath.IsAbs(folder) {
		return Repository{}, fmt.Errorf("choose an existing folder")
	}
	path, refusal := RepositoryRegistration(r.dataRoot, folder)
	if refusal != "" {
		return Repository{}, fmt.Errorf("%s", refusal)
	}
	if r.profileRoot == "" {
		return Repository{}, fmt.Errorf("folder storage is unavailable")
	}
	values, err := readRepositories(r.profileRoot)
	if err != nil {
		return Repository{}, err
	}
	for index, value := range values {
		if strings.EqualFold(value.Path, path) {
			if index == 0 {
				return value, nil
			}
			copy(values[1:index+1], values[:index])
			values[0] = value
			return value, writeRepositories(r.profileRoot, values)
		}
	}
	if len(values) >= repositoryLimit {
		return Repository{}, fmt.Errorf("folder limit reached")
	}
	if r.repositoryGrant != nil {
		if err := r.repositoryGrant(path); err != nil {
			return Repository{}, err
		}
	}
	value := Repository{Path: path, Name: filepath.Base(path)}
	if err := writeRepositories(r.profileRoot, append([]Repository{value}, values...)); err != nil {
		if r.repositoryRevoke != nil {
			_ = r.repositoryRevoke(path)
		}
		return Repository{}, err
	}
	r.registeredFolders = nil
	return value, nil
}

func writeRepositories(root string, values []Repository) error {
	data, err := json.MarshalIndent(repositoryIndex{Repositories: values}, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(root, ".repos-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(append(data, '\n'))
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(root, "repos.json"))
}

func (r *Registry) RemoveRepository(folder string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.removeRepositoryLocked(folder)
}

func (r *Registry) removeRepositoryLocked(folder string) error {
	values, err := readRepositories(r.profileRoot)
	if err != nil {
		return err
	}
	clean := filepath.Clean(folder)
	resolved, _ := finalPath(clean)
	for index, value := range values {
		if !strings.EqualFold(clean, value.Path) && !strings.EqualFold(resolved, value.Path) {
			continue
		}
		info, statErr := os.Stat(value.Path)
		available := statErr == nil && info.IsDir()
		if r.repositoryRevoke != nil && available {
			if current, refusal := RepositoryRegistration(r.dataRoot, value.Path); refusal != "" || !strings.EqualFold(current, value.Path) {
				return fmt.Errorf("the folder now points to a different location")
			}
			if err := r.repositoryRevoke(value.Path); err != nil {
				return err
			}
		}
		remaining := append(append([]Repository{}, values[:index]...), values[index+1:]...)
		if err := writeRepositories(r.profileRoot, remaining); err != nil {
			if r.repositoryGrant != nil && available {
				_ = r.repositoryGrant(value.Path)
			}
			return err
		}
		r.registeredFolders = nil
		return nil
	}
	return nil
}

func (r *Registry) CreateInRepository(label, agentID, path string, model ...string) (*Session, error) {
	selected, refusal := RepositoryRegistration(r.dataRoot, path)
	if refusal != "" {
		return nil, errors.New(refusal)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	repos, err := readRepositories(r.profileRoot)
	if err != nil {
		return nil, err
	}
	for _, repo := range repos {
		if strings.EqualFold(repo.Path, selected) {
			return r.createInChatFolderLocked(label, agentID, repo.Path, nil, "b", "operator", "", firstModel(model))
		}
	}
	return nil, fmt.Errorf("select a registered repository")
}

// CreateWithPickedFolder uses the desktop's existing folder registration policy.
func (r *Registry) CreateWithPickedFolder(label, agentID, folder string, model ...string) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !filepath.IsAbs(folder) {
		return nil, errors.New("choose an existing folder")
	}
	path, refusal := RepositoryRegistration(r.dataRoot, folder)
	if refusal != "" {
		return nil, errors.New(refusal)
	}
	registered, err := r.folderRegisteredLocked(path)
	if err != nil {
		return nil, err
	}
	repo, err := r.addRepositoryLocked(path)
	if err != nil {
		return nil, err
	}
	item, err := r.createInChatFolderLocked(label, agentID, repo.Path, nil, "b", "operator", "", firstModel(model))
	if err != nil && !registered {
		err = errors.Join(err, r.removeRepositoryLocked(path))
	}
	return item, err
}

func RepositoryRegistration(dataRoot, repo string) (string, string) {
	clean := filepath.Clean(repo)
	if strings.HasPrefix(filepath.VolumeName(clean), `\\`) {
		return "", "A network path cannot be used. Choose a local folder."
	}
	resolved, err := finalPath(clean)
	if err != nil {
		return "", "This folder does not exist or cannot be read. Choose an existing folder."
	}
	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return "", "This path is not a folder. Choose an existing folder."
	}
	if strings.HasPrefix(filepath.VolumeName(resolved), `\\`) || filepath.Dir(resolved) == resolved {
		return "", "A drive or network root cannot be used. Choose a folder inside the drive."
	}
	// Registration may grant the tool identity access to this folder.
	if reason := protectedRepoFolder(resolved); reason != "" {
		return "", reason
	}
	if dataRoot != "" {
		root := filepath.Clean(dataRoot)
		if value, err := finalPath(root); err == nil {
			root = value
		}
		if pathWithin(root, resolved) {
			return "", "This folder is inside the application data folder. Choose a folder outside it."
		}
		if pathWithin(resolved, root) {
			return "", "This folder contains the application data folder. Choose a different folder."
		}
	}
	return resolved, ""
}

func protectedRepoFolder(resolved string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if real, realErr := finalPath(home); realErr == nil {
			home = real
		}
		if strings.EqualFold(filepath.Clean(home), filepath.Clean(resolved)) {
			return "Your home folder cannot be used. Choose a folder inside it."
		}
	}
	for _, name := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		root := os.Getenv(name)
		if root == "" {
			continue
		}
		if real, err := finalPath(root); err == nil {
			root = real
		}
		if strings.EqualFold(filepath.Clean(root), filepath.Clean(resolved)) || pathWithin(root, resolved) {
			return "A Windows or Program Files folder cannot be used. Choose a different folder."
		}
	}
	return ""
}
