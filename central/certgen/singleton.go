package certgen

import (
	"github.com/stackrox/rox/pkg/sync"
)

var (
	once     sync.Once
	instance Service
)

// ServiceSingleton returns the singleton instance of the certgen service.
func ServiceSingleton() Service {
	once.Do(func() {
		instance = NewService()
	})
	return instance
}
