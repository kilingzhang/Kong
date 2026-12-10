//go:build !darwin || ios

package hostsys

import "errors"

func InspectFileExtensionDefault(rawExt string) (FileAssociationInfo, error) {
	ext, err := NormalizeFileExtension(rawExt)
	if err != nil {
		return FileAssociationInfo{}, err
	}
	return FileAssociationInfo{Extension: ext}, errors.New("default file association inspection is only supported on macOS")
}

func SetKongDefaultForExtension(rawExt string) (FileAssociationInfo, error) {
	ext, err := NormalizeFileExtension(rawExt)
	if err != nil {
		return FileAssociationInfo{}, err
	}
	return FileAssociationInfo{Extension: ext}, errors.New("default file association configuration is only supported on macOS")
}
