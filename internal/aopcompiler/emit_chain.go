package aopcompiler

import (
	"fmt"
	"go/types"
	"slices"
	"strings"
)

func (w *wrapper) chain() {
	// No exact instance matched and the generic declaration is not woven.
	if len(w.hooks) == 0 {
		if len(w.results) == 0 {
			w.line("%s", w.call())
		} else {
			w.line("return %s", w.call())
		}
		return
	}
	w.rt = w.importAs(RuntimePath)
	var receiver string
	if r := w.sig.Recv(); r != nil {
		receiver = types.TypeString(r.Type(), types.RelativeTo(w.u.pkg))
	}
	fmt.Fprintf(&w.meta, "var %s = %s.Meta{Package:%q, Receiver:%q, Method:%q, HasContext:%t, HasError:%t}\n",
		w.metaName, w.rt, w.u.pkg.Path(), receiver, w.decl.Name.Name, hasContext(w.original), hasError(w.original))
	if hasContext(w.original) {
		w.ctx = w.args[0]
	} else {
		w.ctx = w.prefix + "ctx"
		w.line("%s := %s()", w.ctx, w.bridge("Background"))
	}

	w.line("type %sresults struct {", w.prefix)
	n := businessResults(w.original)
	for i, typ := range w.results[:n] {
		w.line("v%d %s", i, typ)
	}
	w.line("written [%d]bool", n)
	w.line("}")
	out := w.prefix + "result"
	w.line("var %s %sresults", out, w.prefix)
	w.layer(0, out)
}

func (w *wrapper) call() string {
	args := slices.Clone(w.args)
	if w.original.Variadic() {
		args[len(args)-1] += "..."
	}
	if w.receiver != "" {
		args = append([]string{w.receiver}, args...)
	}
	return w.bodyName + "(" + strings.Join(args, ", ") + ")"
}

func (w *wrapper) returnValues(out, err string) string {
	var values []string
	for i := range businessResults(w.original) {
		values = append(values, fmt.Sprintf("%s.v%d", out, i))
	}
	if hasError(w.original) {
		values = append(values, err)
	}
	return strings.Join(values, ", ")
}

// Each layer owns its argument variables and result storage.
func (w *wrapper) layer(i int, out string) {
	h := w.hooks[i]
	next, frame, err := w.prefix+"proceed", w.prefix+"frame", w.prefix+"err"
	var param string
	if h.proceedContext || h.dynamic {
		param = w.ctx + " " + w.rt + "." + bridgeContext
	}
	w.line("%s := func(%s) error {", next, param)
	w.line("%s = %sresults{}", out, w.prefix)
	if i+1 < len(w.hooks) {
		// Publish the downstream results only on a normal return. A retry or
		// a recovered panic must never expose a partially written attempt.
		child := fmt.Sprintf("%sresult%d", w.prefix, i+1)
		w.line("var %s %sresults", child, w.prefix)
		w.line("%s := func() error {", err)
		if len(w.args) != 0 {
			args := strings.Join(w.args, ", ")
			w.line("%s := %s", args, args)
		}
		w.layer(i+1, child)
		w.line("}()")
		w.line("%s = %s", out, child)
	} else {
		w.callBody(out, err)
	}
	w.line("return %s", err)
	w.line("}")
	w.start(h, frame, next, out)
	call := fmt.Sprintf("%s(%s, %s.Point(%s.Point()))", w.aspect(h), w.ctx, w.rt, frame)
	if i > 0 {
		w.line("return %s", call)
		return
	}
	w.line("%s := %s", err, call)
	w.returnResults(out, err)
}

// Go finishes the call, including its defers, before assigning any result.
func (w *wrapper) callBody(out, err string) {
	w.line("var %s error", err)
	if lhs := w.returnValues(out, err); lhs != "" {
		w.line("%s = %s", lhs, w.call())
	} else {
		w.line("%s", w.call())
	}
	for i := range businessResults(w.original) {
		w.line("%s.written[%d] = true", out, i)
	}
}

// Only the outermost layer converts the aspect error to the target signature.
func (w *wrapper) returnResults(out, err string) {
	if !hasError(w.original) {
		w.line("if %s != nil { panic(%s.UnhandledError{Meta:%s, Err:%s}) }", err, w.rt, w.metaName, err)
	}
	if values := w.returnValues(out, err); values != "" {
		w.line("return %s", values)
	}
}

func (w *generator) aspect(h hook) string {
	if h.ann != nil && h.ann.registration.pkg != w.u.pkg {
		return w.importAs(h.ann.registration.pkg.Path()) + "." + h.bridge
	}
	if h.value != nil {
		return h.value.name + ".Process"
	}
	fn := h.fn.Name()
	if h.fn.Pkg() != w.u.pkg {
		fn = w.importAs(h.fn.Pkg().Path()) + "." + fn
	}
	if len(h.typeArgs) != 0 {
		fn += "[" + w.types(h.typeArgs) + "]"
	}
	return fn
}

// frameConstructor selects the runtime entry and its fixed arguments.
func (w *wrapper) frameConstructor(h hook, next, out string) (string, []string) {
	meta, written := "&"+w.metaName, out+".written[:]"
	proceedCtx := h.proceedContext || h.dynamic
	setCtx := h.setContext || (h.dynamic && hasContext(w.original))
	needRecv := len(h.receivers) > 0 || (h.dynamic && w.receiver != "")
	if !needRecv && !proceedCtx {
		return "Start", []string{meta, written, next}
	}
	recv := "nil"
	if needRecv {
		recv = w.receiver
	}
	if proceedCtx && setCtx {
		return "StartContext", []string{meta, recv, written, "&" + w.ctx, next}
	}

	// StartFull takes exactly one continuation. The plain closure already
	// reads the latest arguments, including a context replaced by SetArg.
	call, ctx, callCtx := next, "nil", "nil"
	if proceedCtx {
		call, ctx, callCtx = "nil", w.ctx, next
	}
	return "StartFull", []string{meta, recv, written, call, ctx, callCtx}
}

// Even lazy providers create Go initialization dependencies when referenced
// by the wrapper. Keep the dependency graph and the emitted slots in sync.
func (t *target) boundAnnotations(h hook) []*annotation {
	if h.dynamic {
		return t.annotations
	}
	return h.reads
}

func (w *wrapper) bridge(name string) string { return w.rt + "." + bridgePrefix + name }

func (w *wrapper) start(h hook, frame, next, out string) {
	start, args := w.frameConstructor(h, next, out)
	if h.dynamic {
		for i := range w.sig.Params().Len() {
			if name := w.sig.Params().At(i).Name(); name != "" && name != "_" {
				args = append(args, fmt.Sprintf("%s(%q, &%s)", w.bridge("Input"), name, w.args[i]))
			}
		}
		for i := range businessResults(w.original) {
			args = append(args, fmt.Sprintf("%s(%d, &%s.v%d)", w.bridge("Output"), i, out, i))
		}
	} else {
		for _, s := range h.slots {
			if s.name == "" {
				args = append(args, fmt.Sprintf("%s(%d, &%s.v%d)", w.bridge("Output"), s.index, out, s.index))
			} else {
				args = append(args, fmt.Sprintf("%s(%q, &%s)", w.bridge("Input"), s.name, w.args[s.index]))
			}
		}
	}
	for _, a := range w.boundAnnotations(h) {
		args = append(args, w.annotationSlot(a, h.dynamic))
	}
	w.line("%s := %s(%s)", frame, w.bridge(start), strings.Join(args, ", "))
	w.line("defer %s.Close()", frame)
}

func (w *wrapper) annotationSlot(a *annotation, lazy bool) string {
	if a.dynamic {
		var arg string
		if a.withMeta {
			arg = w.metaName
		}
		var fn string
		if id := a.factory; id != nil {
			fn = id.Name
			if args := w.u.info.Instances[id].TypeArgs; args.Len() > 0 {
				fn += "[" + w.types(slices.Collect(args.Types())) + "]"
			}
		} else {
			fn = a.value.name
		}
		if lazy {
			if a.withMeta {
				w.needLazyMeta = true
				return fmt.Sprintf("%s(%slazyMeta(%s, %s))", w.bridge("Ann"), w.prefix, fn, w.metaName)
			}
			if a.factory != nil {
				return fmt.Sprintf("%s(%s)", w.bridge("Ann"), fn)
			}
			if _, unnamed := w.u.info.TypeOf(a.value.expr).(*types.Signature); unnamed {
				return fmt.Sprintf("%s(%s)", w.bridge("Ann"), fn)
			}
			w.needLazy = true
			return fmt.Sprintf("%s(%slazy(%s))", w.bridge("Ann"), w.prefix, fn)
		}
		return fmt.Sprintf("%s(%s(%s))", w.bridge("Ann"), fn, arg)
	}
	if slot, ok := w.static[a]; ok {
		return slot
	}
	slot := fmt.Sprintf("%sannSlot%d", w.prefix, len(w.static))
	var value string
	if a.value == nil {
		value = w.typeName(a.typ) + "{" + a.fields + "}"
	} else {
		value = a.value.name
	}
	fmt.Fprintf(&w.meta, "var %s = %s(%s)\n", slot, w.bridge("Ann"), value)
	w.static[a] = slot
	return slot
}
