package fs

import (
	"os"

	"github.com/spf13/afero"
)

var Fs = afero.NewOsFs()

func LstatIfPossible(path string) (os.FileInfo, bool, error) {
	if lstater, ok := Fs.(afero.Lstater); ok {
		info, supported, err := lstater.LstatIfPossible(path)
		if supported {
			return info, true, err
		}
		_, isMemMapFs := Fs.(*afero.MemMapFs)
		return info, isMemMapFs, err
	}
	info, err := Fs.Stat(path)
	_, isMemMapFs := Fs.(*afero.MemMapFs)
	return info, isMemMapFs, err
}
