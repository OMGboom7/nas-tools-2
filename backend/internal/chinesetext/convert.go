// Package chinesetext provides the project's shared Traditional to Simplified converter.
package chinesetext

import (
	"sync"

	"github.com/longbridgeapp/opencc"
)

var converter = sync.OnceValues(func() (*opencc.OpenCC, error) { return opencc.New("t2s") })
var convertMu sync.Mutex

func Simplified(text string) (string, error) {
	cc, err := converter()
	if err != nil {
		return "", err
	}
	convertMu.Lock()
	defer convertMu.Unlock()
	return cc.Convert(text)
}
