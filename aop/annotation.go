package aop

import "github.com/hyperf/hf/aop/internal/runtime"

// OnAnnotation binds a primary aspect to a named struct annotation A.
// A target sees registrations in its own package and its direct imports.
// HF permits one visible registration per annotation type. Write WithAspect,
// WithPriority and signature requirements directly at the call site.
func OnAnnotation[A any](aspect Aspect, opts ...weaveOption) annotationRule {
	return annotationRule{}
}

// WithAnnotation attaches one or more annotations to a Weave rule. Each must
// be a named struct value A or a non-nil func() A or func(Meta) A provider.
// A cannot implement Aspect. An annotation can carry metadata without a listener.
func WithAnnotation(annotations ...any) weaveOption { return weaveOption{} }

// Annotation returns the annotation of type A, or its zero value and false
// if the target has no such annotation.
func Annotation[A any](p Point) (A, bool) { return runtime.Annotation[A](handle(p)) }
