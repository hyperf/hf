package aop

// Distinct marker types keep listener declarations out of Require and
// restrict Exclude to matchers. HF validates the form of each option.
type rule struct{}
type annotationRule struct{}
type weaveOption struct{}

// Weave selects a function, method expression, exact generic instance or
// Matcher. Declare it as var _ = aop.Weave(target, aop.WithAspect(...)).
// Targets may belong to the current package or another module package in the
// active build. Write options directly in the call and include WithAspect or
// WithAnnotation.
func Weave[T any](target T, opts ...weaveOption) rule { return rule{} }

// WithAspect adds one or more aspects in outer-to-inner order at equal
// priority. HF requires a concrete static type and a directly resolvable
// Process method or Func. Interface values and nil are invalid.
func WithAspect(aspects ...Aspect) weaveOption { return weaveOption{} }

// WithPriority sets the priority of the aspects bound directly by Weave
// or OnAnnotation. Use at most one integer constant per declaration. Higher
// values wrap lower ones. The default is zero. Weave requires WithAspect
// when setting a priority and leaves annotation listeners' priorities intact.
func WithPriority(priority int) weaveOption { return weaveOption{} }

// WithRequireContext requires every target of the declaration to have
// context.Context as its first non-receiver parameter.
func WithRequireContext() weaveOption { return weaveOption{} }

// WithRequireError requires every target of the declaration to return
// error as its last result.
func WithRequireError() weaveOption { return weaveOption{} }

// Matcher selects a set of declarations for Weave.
type Matcher struct{}

// Match selects declarations by constant patterns such as "Load*" or
// "Service.Get*". Without In, patterns match the current package. Each
// pattern must match. A wildcard never crosses a dot. HF skips aspect
// Process methods.
func Match(patterns ...string) Matcher { return Matcher{} }

// In selects the target package import path for a Match rule. pkgPath must be
// a compile-time string constant and In may appear at most once in a chain.
// In and Exclude may be chained in either order.
func (Matcher) In(pkgPath string) Matcher { return Matcher{} }

// Exclude filters the targets selected by Match. Each constant pattern must
// match the original selection and at least one target must remain.
func (Matcher) Exclude(patterns ...string) Matcher { return Matcher{} }

// Require guards one or more Weave rules, each activating at least one aspect.
// Use var _ = aop.Require(aop.Weave(...), ...) to panic at package
// initialization if the HF compiler did not process the rules.
func Require(rules ...rule) rule {
	panic("aop: required weaving was not applied; use hf go, hf test or hf build")
}
