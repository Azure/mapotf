package backup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	filesystem "github.com/Azure/mapotf/pkg/fs"
	"github.com/spf13/afero"
)

const BackupExtension = ".mptfbackup"
const NewFileExtension = ".mptfnew"

func BackupFolder(dir string) error {
	terraformFile, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*.tf"))
	if err != nil {
		return fmt.Errorf("cannot list terraform files in %s:%+v", dir, err)
	}
	for _, file := range terraformFile {
		if err := BackupFile(file); err != nil {
			return err
		}
	}
	return nil
}

// BackupFile preserves the first version of one selected file.
func BackupFile(file string) error {
	backupFile := file + BackupExtension
	if err := validateSidecar(backupFile); err != nil {
		return err
	}
	if err := rejectSymlink(file); err != nil {
		return err
	}
	exist, err := afero.Exists(filesystem.Fs, backupFile)
	if err != nil {
		return fmt.Errorf("cannot check backup file %s:%+v", backupFile, err)
	}
	if exist {
		return nil
	}
	content, err := afero.ReadFile(filesystem.Fs, file)
	if err != nil {
		return fmt.Errorf("cannot read terraform file %s:%+v", file, err)
	}
	info, err := filesystem.Fs.Stat(file)
	if err != nil {
		return fmt.Errorf("cannot get permission of terraform file %s:%+v", file, err)
	}
	if err = afero.WriteFile(filesystem.Fs, backupFile, content, info.Mode()); err != nil {
		return fmt.Errorf("cannot write backup file %s:%+v", backupFile, err)
	}
	return nil
}

// ResetFile restores only the selected file's backup, when present.
func ResetFile(file string) error {
	backupFile := file + BackupExtension
	if err := validateSidecar(backupFile); err != nil {
		return err
	}
	if err := rejectSymlink(file); err != nil {
		return err
	}
	exist, err := afero.Exists(filesystem.Fs, backupFile)
	if err != nil {
		return fmt.Errorf("cannot check backup file %s:%+v", backupFile, err)
	}
	if !exist {
		return nil
	}
	return restoreBackupFile(backupFile)
}

// ClearBackupFile removes only the selected file's backup, when present.
func ClearBackupFile(file string) error {
	backupFile := file + BackupExtension
	if err := validateSidecar(backupFile); err != nil {
		return err
	}
	exist, err := afero.Exists(filesystem.Fs, backupFile)
	if err != nil {
		return fmt.Errorf("cannot check backup file %s:%+v", backupFile, err)
	}
	if !exist {
		return nil
	}
	if err := filesystem.Fs.Remove(backupFile); err != nil {
		return fmt.Errorf("cannot delete backup file %s:%+v", backupFile, err)
	}
	return nil
}

func Reset(dir string) error {
	backupFiles, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*"+BackupExtension))
	if err != nil {
		return fmt.Errorf("cannot list backup files in %s:%+v", dir, err)
	}
	newFileIndicators, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*"+NewFileExtension))
	if err != nil {
		return fmt.Errorf("cannot list new file indicators in %s:%+v", dir, err)
	}
	for _, file := range backupFiles {
		if err := validateSidecar(file); err != nil {
			return err
		}
		if err := rejectSymlink(strings.TrimSuffix(file, BackupExtension)); err != nil {
			return err
		}
	}
	for _, indicator := range newFileIndicators {
		if err := validateSidecar(indicator); err != nil {
			return err
		}
		newFile := strings.TrimSuffix(indicator, NewFileExtension)
		if err := rejectSymlink(newFile); err != nil {
			return err
		}
	}
	err = restoreBackup(dir)
	if err != nil {
		return err
	}
	return removeNewFiles(dir)
}

func removeNewFiles(dir string) error {
	newFileIndicators, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*"+NewFileExtension))
	if err != nil {
		return fmt.Errorf("cannot list new file indicators in %s:%+v", dir, err)
	}
	for _, newFileIndicator := range newFileIndicators {
		if err := validateSidecar(newFileIndicator); err != nil {
			return err
		}
		newFile, _ := strings.CutSuffix(newFileIndicator, NewFileExtension)
		if err := rejectSymlink(newFile); err != nil {
			return err
		}
		if err = filesystem.Fs.Remove(newFile); err != nil {
			return fmt.Errorf("cannot delete new file %s:%+v", newFile, err)
		}
		if err = filesystem.Fs.Remove(newFileIndicator); err != nil {
			return fmt.Errorf("cannot delete new file indicator in %s:%+v", newFileIndicator, err)
		}
	}
	return nil
}

func restoreBackup(dir string) error {
	backupFiles, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*"+BackupExtension))
	if err != nil {
		return fmt.Errorf("cannot list backup files in %s:%+v", dir, err)
	}
	for _, backupFile := range backupFiles {
		if err := restoreBackupFile(backupFile); err != nil {
			return err
		}
	}
	return nil
}

func restoreBackupFile(backupFile string) error {
	if err := validateSidecar(backupFile); err != nil {
		return err
	}
	content, err := afero.ReadFile(filesystem.Fs, backupFile)
	if err != nil {
		return fmt.Errorf("cannot read backup file %s:%+v", backupFile, err)
	}
	originalFile := strings.TrimSuffix(backupFile, BackupExtension)
	if err := rejectSymlink(originalFile); err != nil {
		return err
	}
	info, err := getFilePerm(originalFile, backupFile, err)
	if err != nil {
		return err
	}
	if err = afero.WriteFile(filesystem.Fs, originalFile, content, info.Mode()); err != nil {
		return fmt.Errorf("cannot write original file %s:%+v", originalFile, err)
	}
	if err = filesystem.Fs.Remove(backupFile); err != nil {
		return fmt.Errorf("cannot delete backup file %s:%+v", backupFile, err)
	}
	return nil
}

func ClearBackup(dir string) error {
	backupFiles, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*"+BackupExtension))
	if err != nil {
		return fmt.Errorf("cannot list backup files in %s:%+v", dir, err)
	}
	newFileIndicators, err := afero.Glob(filesystem.Fs, filepath.Join(dir, "*"+NewFileExtension))
	if err != nil {
		return fmt.Errorf("cannot list new file indicators in %s:%+v", dir, err)
	}
	files := append(backupFiles, newFileIndicators...)
	for _, sidecar := range files {
		if err := validateSidecar(sidecar); err != nil {
			return err
		}
	}
	for _, backupFile := range files {
		// delete the backup file
		if err = filesystem.Fs.Remove(backupFile); err != nil {
			return fmt.Errorf("cannot delete backup file %s:%+v", backupFile, err)
		}
	}
	return nil
}

func validateSidecar(path string) error {
	if err := rejectSymlink(path); err != nil {
		return err
	}
	tracked, err := isGitTracked(path)
	if err != nil {
		return fmt.Errorf("cannot verify sidecar %s is untracked: %w", path, err)
	}
	if tracked {
		return fmt.Errorf("refusing to process tracked mapotf sidecar %s", path)
	}
	return nil
}

func rejectSymlink(path string) error {
	info, supported, err := filesystem.LstatIfPossible(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot inspect path %s: %w", path, err)
	}
	if err == nil && !supported {
		return fmt.Errorf("cannot verify path %s is not a symlink", path)
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to use symlink path %s", path)
	}
	return nil
}

func isGitTracked(path string) (bool, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	for dir := filepath.Dir(absolutePath); ; dir = filepath.Dir(dir) {
		exists, err := afero.Exists(filesystem.Fs, filepath.Join(dir, ".git"))
		if err != nil {
			return false, err
		}
		if exists {
			gitPath, err := exec.LookPath("git")
			if err != nil {
				return false, err
			}
			relativePath, err := filepath.Rel(dir, absolutePath)
			if err != nil {
				return false, err
			}
			command := exec.Command(gitPath, "-c", "core.fsmonitor=false", "-C", dir, "ls-files", "--error-unmatch", "--", filepath.ToSlash(relativePath))
			if err := command.Run(); err == nil {
				return true, nil
			} else {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
					return false, nil
				}
				return false, fmt.Errorf("git ls-files failed: %w", err)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
	}
}

func getFilePerm(originalFile string, backupFile string, err error) (os.FileInfo, error) {
	var info os.FileInfo
	for _, path := range []string{originalFile, backupFile} {
		info, err = filesystem.Fs.Stat(path)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("cannot get permission of backup file %s:%+v", backupFile, err)
	}
	return info, nil
}
