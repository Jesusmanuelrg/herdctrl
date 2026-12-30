package main

import (
	"herdctrl/internal/check"
)

var errUnpacks = sorry("refused, because the files in these changes would fill this computer")

func unpacks(patch []byte) error {
	if check.Fills(patch) {
		return errUnpacks
	}
	return nil
}
