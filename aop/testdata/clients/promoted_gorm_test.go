//go:build promoted_gorm

package clients_test

import (
	"example.org/aopclients/probe"
	"github.com/hyperf/hf/aop"
	"gorm.io/gorm"
)

// Apply is promoted from *gorm.Config.
var _ = aop.Weave((*gorm.DB).Apply, aop.WithAspect(aop.Func(probe.Trace)))
