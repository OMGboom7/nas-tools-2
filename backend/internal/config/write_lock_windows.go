package config

import (
	"errors"
	"time"

	"github.com/0xforee/nas-tools/backend/internal/winlock"
)

func lockConfigWrite(path string) (func(), error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		release, err := winlock.Hold(path+".lock", true)
		if !errors.Is(err, winlock.ErrBusy) || time.Now().After(deadline) {
			return release, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
