// Package aop declares compile-time aspects, annotations, and weaving rules
// processed by the HF toolchain (hf go, hf test, hf build).
//
// # Declaring Rules
//
// Bind aspects and annotations in package-level blank variable declarations
// using [Weave] or [OnAnnotation]. A single unified syntax covers targets in
// the current package, sibling packages, and third-party module dependencies:
//
//	var _ = aop.Weave((*Service).Load, aop.WithAspect(aop.Func(Trace)))
//	var _ = aop.Weave(aop.Match("Get*").In("example.com/store"), aop.WithAspect(Log{}))
//
// A plain go build leaves these declarations inactive. Wrap mandatory rules in
// [Require] so an unwoven build fails loudly during package initialization:
//
//	var _ = aop.Require(
//		aop.Weave((*Service).Load, aop.WithAspect(Auth{})),
//	)
//
// # Execution Model and Performance
//
// Every aspect implements [Aspect] (or adapts a named function with [Func]) as
// a single synchronous around hook. Calling [Point.Proceed] or
// [Point.ProceedContext] invokes the next layer and may be skipped or retried
// sequentially.
//
// At compile time, HF analyzes each aspect's [Point] access. Direct accessors
// ([Arg], [SetArg], [Result], [SetResult], [SetValue], [Receiver],
// [Annotation]), local aliases, and unwoven same-package helpers bind only the
// slots actually used and stay on the zero-allocation fast path. Synchronous
// cross-package helpers, callbacks, or dynamic keys automatically fall back to
// full dynamic slots for that layer alone.
//
// Use [github.com/hyperf/hf/aop/aoptest] to unit-test aspects directly under
// native go test without invoking the HF compiler.
package aop
