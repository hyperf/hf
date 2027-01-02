//go:build promoted_gin

package clients_test

import (
	"example.org/aopclients/probe"
	"github.com/gin-gonic/gin"
	"github.com/hyperf/hf/aop"
)

// GET is promoted from *gin.RouterGroup.
var _ = aop.Weave((*gin.Engine).GET, aop.WithAspect(aop.Func(probe.Trace)))
