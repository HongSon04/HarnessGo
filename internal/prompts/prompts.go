// Package prompts is the native Go port of harness2/core/prompts.py: every
// prompt the method sends. Benchmark text arrives as values, never as branches.
//
// The stage prompts are identical across benchmarks; only the model.BenchPrompts
// slots differ. The substrate enters exactly once per authoring prompt, as the
// "# WHAT YOU CAN CHANGE" surface block selected by the SurfaceSpec's name. No
// prompt here names a rubric, a score or a judge.
//
// The string constants in _consts.go are byte-exact copies of the Python
// module-level strings. The builders reproduce Python's str.format semantics
// through render, which substitutes {name} placeholders and unescapes doubled
// braces ({{ -> {, }} -> }) after substitution.
package prompts

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// ProposeOptions are the per-call knobs of Propose. K and Index default to 1
// when zero, matching Python's k=1, index=1 defaults. RoundT set (non-nil)
// selects sequential mode and passes t through.
type ProposeOptions struct {
	K      int
	Index  int
	RoundT *int
}

// _blankRun collapses blank runs left by an empty optional slot (Python's
// re.sub(r"\n{3,}", "\n\n", text)).
var _blankRun = regexp.MustCompile(`\n{3,}`)

// _tidy collapses blank runs left by an empty optional slot and ensures the
// text ends with exactly one newline. Port of prompts._tidy.
func _tidy(text string) string {
	return strings.TrimSpace(_blankRun.ReplaceAllString(text, "\n\n")) + "\n"
}

// render substitutes {name} placeholders in tmpl with vars and then unescapes
// doubled braces, matching Python's str.format semantics: {{ -> { and }} -> }.
// A placeholder whose name is not in vars is left untouched (Python's
// str.format would raise KeyError; the port keeps the literal token instead of
// panicking). A single unmatched brace is emitted literally.
func render(tmpl string, vars map[string]string) string {
	var b strings.Builder
	b.Grow(len(tmpl))
	for i := 0; i < len(tmpl); i++ {
		c := tmpl[i]
		switch c {
		case '{':
			if i+1 < len(tmpl) && tmpl[i+1] == '{' {
				b.WriteByte('{')
				i++
				continue
			}
			end := strings.IndexByte(tmpl[i+1:], '}')
			if end >= 0 {
				name := tmpl[i+1 : i+1+end]
				if v, ok := vars[name]; ok {
					b.WriteString(v)
					i += end + 1
					continue
				}
			}
			b.WriteByte('{')
		case '}':
			if i+1 < len(tmpl) && tmpl[i+1] == '}' {
				b.WriteByte('}')
				i++
				continue
			}
			b.WriteByte('}')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// _work is the "# THE WORK" block. Port of prompts._work.
func _work(bp model.BenchPrompts) string {
	return "# THE WORK\n\n" + strings.TrimSpace(bp.Work)
}

// _lens is the "# DOMAIN AND TASK LENS" block; empty when the adapter says
// nothing. Port of prompts._lens.
func _lens(bp model.BenchPrompts) string {
	body := strings.TrimSpace(bp.DomainGuidance)
	if body == "" {
		return ""
	}
	return "# DOMAIN AND TASK LENS\n\n" + body
}

// _surfacePart returns an exact span of a SURFACE block, so no pack-specific
// copy of it can drift. Port of prompts._surface_part.
func _surfacePart(surfaceMD, start, end string) string {
	i := strings.Index(surfaceMD, start)
	if i < 0 {
		return ""
	}
	j := len(surfaceMD)
	if end != "" {
		if k := strings.Index(surfaceMD, end); k >= 0 {
			j = k
		}
	}
	if j < i {
		j = i
	}
	return strings.TrimSpace(surfaceMD[i:j])
}

// _SurfaceText is the per-substrate prompt fragments, resolved once at package
// init. Port of prompts._SurfaceText.
type _SurfaceText struct {
	surfaceMD  string
	inv        string
	dom        string
	ttsSurface string
}

// _surfaceTexts is the resolved per-substrate fragment table, keyed by surface
// name. Port of prompts._SURFACE_TEXTS.
var _surfaceTexts = _buildSurfaceTexts()

// _buildSurfaceTexts resolves the per-substrate prompt fragments once. Port of
// prompts._build_surface_texts.
func _buildSurfaceTexts() map[string]_SurfaceText {
	ocTTS := strings.Join([]string{
		_TTS_SURFACE_HEAD_OPENCODE,
		_surfacePart(_SURFACE_OPENCODE, "THREE RULES THAT DISCARD", "THE DELIVERABLE'S SHAPE"),
		_surfacePart(_SURFACE_OPENCODE, "# HOW TO MAKE A CHANGE", ""),
	}, "\n\n")
	cxTTS := strings.Join([]string{
		_TTS_SURFACE_HEAD_CODEX,
		_surfacePart(_SURFACE_CODEX, "A skill only exists", "THE DELIVERABLE'S SHAPE"),
		_surfacePart(_SURFACE_CODEX, "# HOW TO MAKE A CHANGE", ""),
	}, "\n\n")
	return map[string]_SurfaceText{
		"opencode": {
			surfaceMD: _SURFACE_OPENCODE,
			inv: strings.Replace(_INV_TEMPLATE, "__LOOP_LEVER__",
				"`plugin/<name>.ts` hook -- for example, preventing exit before a "+
					"{deliverable} exists", 1),
			dom: strings.Replace(_DOM_TEMPLATE, "__TRIGGER_SENTENCE__",
				"A skill exists only once its name appears in the always-on text: write that "+
					"trigger line in the same edit.", 1),
			ttsSurface: ocTTS,
		},
		"codex": {
			surfaceMD: _SURFACE_CODEX,
			inv: strings.Replace(_INV_TEMPLATE, "__LOOP_LEVER__",
				"hook in `.codex/hooks.json` -- for example, blocking a finish before a "+
					"{deliverable} exists, with a corrective reason", 1),
			dom: strings.Replace(_DOM_TEMPLATE, "__TRIGGER_SENTENCE__",
				"A skill exists only once its name appears in `AGENTS.md` as a trigger: write "+
					"that trigger line in the same edit.", 1),
			ttsSurface: cxTTS,
		},
	}
}

// _surfaceName extracts the surface name from a model.SurfaceSpec or a string.
func _surfaceName(surface any) (string, bool) {
	switch s := surface.(type) {
	case string:
		return s, true
	case model.SurfaceSpec:
		return s.Name, true
	case *model.SurfaceSpec:
		if s == nil {
			return "", false
		}
		return s.Name, true
	default:
		return "", false
	}
}

// _st resolves the per-substrate prompt fragments for a surface. Port of
// prompts._st.
func _st(surface any) (_SurfaceText, error) {
	name, ok := _surfaceName(surface)
	if ok {
		if got, found := _surfaceTexts[name]; found {
			return got, nil
		}
	}
	known := make([]string, 0, len(_surfaceTexts))
	for k := range _surfaceTexts {
		known = append(known, pyRepr(k))
	}
	sort.Strings(known)
	return _SurfaceText{}, fmt.Errorf("no prompt surface for %s; known: [%s]",
		pyRepr(name), strings.Join(known, ", "))
}

// pyRepr renders a Python-style repr of a string for error messages, matching
// CPython's repr() rules: single quotes unless the string contains a single
// quote and no double quote (then double quotes), with backslashes, the chosen
// quote and control characters escaped.
func pyRepr(s string) string {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == rune(quote):
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// _ttsPropose is propose(), in the tts pack's words. Port of prompts._tts_propose.
func _ttsPropose(bp model.BenchPrompts, dim string, st _SurfaceText, k, index int) string {
	levers := bp.DomLevers
	if dim == "INV" {
		levers = bp.InvLevers
	}
	tmpl := _TTS_DOM
	if dim == "INV" {
		tmpl = _TTS_INV
	}
	block := render(tmpl, map[string]string{
		"deliverable": bp.DeliverableWord,
		"domain":      bp.DomainWord,
		"levers":      strings.TrimSpace(levers),
	})
	where := "Do not hedge toward an average or try to cover every base -- commit to the single " +
		"most defensible version of your dimension. A later stage compares and merges."
	if k > 1 {
		where = fmt.Sprintf("You are candidate %d of %d on this dimension, drawn independently from "+
			"the same evidence and never shown the others. ", index, k) + where
	}
	dimName := "DOMAIN"
	if dim == "INV" {
		dimName = "INVARIANT"
	}
	lead := fmt.Sprintf("You are the %s harness editor for one "+
		"task in this %s. You have the CURRENT real task, FULL rollouts of "+
		"it under the current (base) harness, the current harness files, and this area's "+
		"library of what was adopted for earlier tasks.", dimName, bp.DomainWord)
	parts := []string{
		lead,
		_work(bp),
		_lens(bp),
		block,
		render(_TTS_GENERALIZE, map[string]string{
			"domain_word":       bp.DomainWord,
			"DOMAIN_WORD_UPPER": strings.ToUpper(bp.DomainWord),
		}),
		_TTS_HOW,
		where,
	}
	if strings.TrimSpace(bp.Yardstick) != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+strings.TrimSpace(bp.Yardstick))
	}
	parts = append(parts, ANSWER_FREE, EVIDENCE_BOUNDARY, st.ttsSurface)
	return _tidy(strings.Join(parts, "\n\n"))
}

// _ttsAggregate is aggregate(), in the tts pack's words. Port of
// prompts._tts_aggregate.
func _ttsAggregate(bp model.BenchPrompts, st _SurfaceText, k, index int) string {
	n := 2 * k
	plural := ""
	if k > 1 {
		plural = "s"
	}
	have := fmt.Sprintf("# WHAT YOU HAVE\n\n"+
		"%d rollout%s of this task under the unmodified (base) harness, "+
		"and %d dimension-scoped candidate harnesses built on that same base -- %d on the "+
		"INVARIANT dimension (tool and procedure machinery) and %d on the DOMAIN dimension "+
		"(what a professional in this field knows). Each candidate was rolled out ONCE and you "+
		"have that rollout. All of it is in your workspace:\n\n"+
		"    context/task.md               the real task\n"+
		"    context/harness/              the base harness files, and the tree you edit\n"+
		"    context/rollouts/<label>.md   FULL trajectories, untruncated\n"+
		"    context/deliverables/         what each base rollout actually PRODUCED, one "+
		"entry per rollout\n"+
		"    context/pool/<label>/         one per candidate: `harness/` (its files), "+
		"`rollout.md`\n"+
		"                                  and `produced.md` (what its rollout delivered)\n"+
		"    context/library/              earlier tasks' adopted harnesses (browse INDEX.md)\n\n"+
		"Open what each side PRODUCED, not only its trajectory: judging an edit without reading "+
		"its product is guessing.",
		k, plural, n, k, k)
	job := "# YOUR JOB\n\n" +
		"1. Judge each candidate edit from the evidence: did its rollout show it helped, hurt, " +
		"or did nothing versus the base rollouts? The task's user request is the yardstick -- " +
		"completeness against what was asked counts as much as correctness of what was " +
		"produced. An edit whose skill was never loaded or whose rule was ignored changed " +
		"nothing, whatever it says on paper.\n" +
		"2. Synthesize ONE final harness containing only what the evidence supports: merge the " +
		"good parts of both dimensions, resolve overlaps rather than concatenating, keep " +
		"always-on text tiny, and keep every retained skill's trigger line narrow. Adopting a " +
		"single candidate wholesale is valid when it is simply the best state.\n\n" +
		"KEEPING THE BASE UNCHANGED IS A VALID OUTCOME -- if no candidate demonstrably improved " +
		"on base, leave the tree as it is and say KEEP_BASE in your notes. " + _KEEP_BASE
	parallel := ""
	if k > 1 {
		parallel = fmt.Sprintf("You are one of %d synthesizers composing a final from this same evidence in "+
			"parallel, and you will not see the others. Do not aim for the consensus answer -- "+
			"commit to the harness you can defend.", k)
	}
	parts := []string{
		"You are the integration judge and synthesizer. What you emit is what gets ADOPTED: it " +
			"runs on this task, and if selected it enters this area's library where later tasks read " +
			"it. Every rule that bound the candidate proposers binds you -- merging an edit does not " +
			"launder it.",
		_work(bp),
		_lens(bp),
		have,
		job,
		parallel,
	}
	if strings.TrimSpace(bp.Yardstick) != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+strings.TrimSpace(bp.Yardstick))
	}
	parts = append(parts,
		ANSWER_FREE,
		EVIDENCE_BOUNDARY,
		st.ttsSurface,
		"# NOTES FORMAT\n\n"+
			"In your single `<notes>` block, one line per decision:\n\n"+
			"    kept|revised|dropped -> <which edit> -> <the evidence: what the trajectories "+
			"showed, with counts where sets are involved>\n\n"+
			"A decision without evidence attached is a decision the next reader cannot audit.",
	)
	return _tidy(strings.Join(parts, "\n\n"))
}

// _ttsSelect is select(), in the tts pack's words: its own three criteria
// supersede selection_lead, selection_conformance and selection_checks rather
// than layering on them. Port of prompts._tts_select.
func _ttsSelect(bp model.BenchPrompts, n int, poolKind, assetsNote string) string {
	pool := POOL_FINALS_SELECT
	if poolKind == "mixed" {
		pool = POOL_MIXED_SELECT
	}
	looking := "# WHAT YOU ARE LOOKING AT\n\n" +
		"Each candidate is what one agent run produced for the SAME task, in full.\n\n" +
		"    context/task.md              the request, verbatim\n" +
		"    context/source/             the material the work was done from\n" +
		fmt.Sprintf("    context/candidates/<id>.md  what that run PRODUCED -- the "+
			"%s, rendered\n", bp.DeliverableWord) + assetsNote + "\n" +
		"You are choosing between ARTIFACTS. You are not told how any of them was produced and " +
		"you cannot see the runs that made them, so judge each one on what it is, against the " +
		"request and the source -- never on how impressive or thorough it sounds."
	decide := "# HOW TO DECIDE, IN THIS ORDER\n\n" +
		fmt.Sprintf("1. COVERAGE. Is every %s the instructions name present, and does ", bp.DeliverableWord) +
		"each contain every section, field, value or analysis they ask for? Count what the " +
		"request explicitly asks to be produced, computed, stated or explained, and prefer the " +
		"candidate that answers the most of those points.\n\n" +
		"2. CORRECTNESS. Are the values internally consistent -- totals matching their " +
		"components, figures agreeing between files, counts matching what the source actually " +
		"contains? Where candidates disagree on a number, check `context/source/` and prefer " +
		"the one whose derivation the material supports. Reject invented specifics; where the " +
		"source is silent, a candidate that says so is safer than one that fills the gap " +
		"confidently.\n\n" +
		"3. FIDELITY. Required formats, file names and structure, and no placeholder, TODO, " +
		"unresolved note, broken reference or empty required field. A renderer-truncation " +
		"marker inserted for this comparison is not a defect in the original artifact; judge " +
		"only what is actually visible.\n\n" +
		"Length and polish are not merits in themselves. The candidates are independent " +
		"attempts of differing quality, better than each other in different respects, and it is " +
		"entirely possible that the plainest one is the best answer. Pick the best available " +
		"answer, not the most elaborate one."
	return _tidy(strings.Join([]string{
		fmt.Sprintf("You are choosing which of %d candidate ANSWERS to a workplace task should be "+
			"delivered to the person who asked for this work.", n),
		_work(bp),
		pool,
		looking,
		decide,
		ANSWER_FREE_SELECT,
		EVIDENCE_BOUNDARY_SELECT,
		"# OUTPUT FORMAT\n\nFirst the reasoning, then the choice as the very last thing:\n\n" +
			"<why>\nAt most 5 lines. Name the criterion that decided it, and the closest runner-up " +
			"with the specific thing that cost it the pick.\n</why>\n\n" +
			"```choice\n<the id of the single candidate to submit>\n```",
	}, "\n\n"))
}

// Propose builds the job prompt for one INV or DOM candidate. RoundT set means
// sequential mode: pass t. Port of prompts.propose.
func Propose(bp model.BenchPrompts, dim string, surface any, opts ProposeOptions) (string, error) {
	if dim != "INV" && dim != "DOM" {
		return "", fmt.Errorf("unknown proposal dimension %s; expected 'INV' or 'DOM'", pyRepr(dim))
	}
	st, err := _st(surface)
	if err != nil {
		return "", err
	}
	k := opts.K
	if k == 0 {
		k = 1
	}
	index := opts.Index
	if index == 0 {
		index = 1
	}

	if bp.PromptPack == "tts" && opts.RoundT == nil {
		return _ttsPropose(bp, dim, st, k, index), nil
	}
	tmpl := st.dom
	levers := bp.DomLevers
	if dim == "INV" {
		tmpl = st.inv
		levers = bp.InvLevers
	}
	block := render(tmpl, map[string]string{
		"deliverable": bp.DeliverableWord,
		"domain":      bp.DomainWord,
		"levers":      strings.TrimSpace(levers),
	})
	where := ""
	if k > 1 {
		where = fmt.Sprintf("You are candidate %d of %d on this dimension, drawn independently from the "+
			"same evidence.", index, k)
	}
	if opts.RoundT != nil && *opts.RoundT != 0 {
		where += fmt.Sprintf("\n\nThis is round %d. You are editing the checkpoint the previous "+
			"round produced, not the original harness, and the evidence includes every "+
			"earlier round. In this stage `KEEP_BASE` means leave that CURRENT checkpoint "+
			"unchanged; it never resets to the original harness.", *opts.RoundT)
	}
	how := []string{
		"# HOW TO DECIDE WHAT TO CHANGE\n",
		"Every edit must trace to a moment in a trajectory. For each one ask: which run did " +
			"what, and would this text have changed it? If you cannot name the moment, the edit " +
			"is speculation and costs context for nothing. Prefer, in order:",
		"  1. a DIVERGENCE -- the runs disagreed, so the agent can already do it and just " +
			"needs telling. This is the cheapest win.",
		"  2. a repeated concrete failure -- the same error or omission in every run.",
		"  3. a risk visible in a trajectory but not yet realised.",
		"Do not fix what the runs already got right, and do not restate what the harness " +
			"already says clearly; duplicated instruction dilutes the rest.",
	}
	if strings.TrimSpace(where) != "" {
		how = append(how, "", strings.TrimSpace(where))
	}
	how = append(how, "",
		"Do not hedge toward an average or try to cover every base -- commit to the "+
			"single most defensible version of your dimension. A later stage compares and "+
			"merges.")

	parts := []string{
		"You are adapting an autonomous agent's harness.",
		_work(bp),
		_lens(bp),
		block,
		render(GENERALIZE, map[string]string{
			"domain_word":       bp.DomainWord,
			"DOMAIN_WORD_UPPER": strings.ToUpper(bp.DomainWord),
		}),
		strings.Join(how, "\n"),
	}
	if strings.TrimSpace(bp.Yardstick) != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+strings.TrimSpace(bp.Yardstick))
	}
	parts = append(parts, ANSWER_FREE, EVIDENCE_BOUNDARY, st.surfaceMD)
	return _tidy(strings.Join(parts, "\n\n")), nil
}

// Aggregate composes ONE final from all base evidence and all 2k candidates
// (agg-k). Port of prompts.aggregate.
func Aggregate(bp model.BenchPrompts, surface any, k, index int) (string, error) {
	st, err := _st(surface)
	if err != nil {
		return "", err
	}
	if k == 0 {
		k = 1
	}
	if index == 0 {
		index = 1
	}
	if bp.PromptPack == "tts" {
		return _ttsAggregate(bp, st, k, index), nil
	}
	n := 2 * k
	plural := ""
	if k > 1 {
		plural = "s"
	}
	have := fmt.Sprintf("# WHAT YOU HAVE\n\n"+
		"%d rollout%s under the unmodified harness, and %d candidate "+
		"harnesses -- %d on the INV dimension (how the agent works) and %d on the DOM "+
		"dimension (what a practitioner knows). Each candidate was rolled out ONCE and you "+
		"have that rollout.\n\n"+
		"The candidates were sampled separately but share the same task, evidence and likely "+
		"model biases. Agreement is support, not independent proof; contradiction is a reason "+
		"to inspect the trajectories, not to vote.",
		k, plural, n, k, k)
	weigh := "# HOW TO WEIGH THE EVIDENCE\n\n" +
		func() string {
			if k > 1 {
				return fmt.Sprintf("The %d base rollouts are draws from ONE distribution -- ", k)
			}
			return fmt.Sprintf("The %d base rollout is draws from ONE distribution -- ", k)
		}() +
		fmt.Sprintf("read them as a set, not as %d separate stories.\n\n", k) +
		"- A failure that repeats across the base set is a real property of the base harness " +
		"and the strongest thing you can act on. A defect in 1/" + fmt.Sprintf("%d", k) + " is noise, and an edit " +
		"aimed at it is overfitting to one sample.\n" +
		"- Each candidate has ONE rollout, so a single good or bad outcome is weak evidence " +
		"either way. An edit earns its place when a SPECIFIC MOMENT in a trajectory shows " +
		"the mechanism -- 'this looks like good practice' is not evidence; name the moment.\n" +
		"- Judge the downside as heavily as the upside. The costliest failure on this work " +
		"is a run that produces nothing; an edit that helps one rollout and risks emptiness " +
		"elsewhere is a bad edit.\n" +
		"- IF ANY ROLLOUT ASSOCIATED WITH AN EDIT PRODUCED NOTHING, say so explicitly in " +
		"your notes and treat that edit as UNSAFE unless the rest of the evidence is " +
		"overwhelming. Never merge an edit from a non-delivering rollout without stating " +
		"why."
	job := "# YOUR JOB\n\nCompose ONE harness. All of these are valid, judged only on what the " +
		"rollouts support:\n" +
		"- MERGE across candidates -- the expected outcome when an INV edit and a DOM edit each " +
		"earn their place. Resolve the overlaps rather than concatenating.\n" +
		"- ADOPT ONE WHOLESALE if a single candidate is simply the best state.\n" +
		"- KEEP_BASE.\n\n" + _KEEP_BASE
	parallel := ""
	if k > 1 {
		parallel = fmt.Sprintf("You are one of %d aggregators composing a final from this same evidence in "+
			"parallel, and you will not see the others. Do not aim for the consensus answer -- "+
			"commit to the harness you can defend.", k)
	}
	parts := []string{
		"You are composing THE final harness for one piece of work. What you emit is what gets " +
			"ADOPTED: it runs on this task, and if selected it enters this area's library where " +
			"later tasks read it. Every rule that bound the candidate proposers binds you -- you " +
			"are the last gate, and merging an edit launders it.",
		_work(bp),
		_lens(bp),
		have,
		weigh,
		job,
		parallel,
	}
	if strings.TrimSpace(bp.Yardstick) != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+strings.TrimSpace(bp.Yardstick))
	}
	maxK := k - 1
	if maxK < 2 {
		maxK = 2
	}
	parts = append(parts,
		ANSWER_FREE,
		EVIDENCE_BOUNDARY,
		st.surfaceMD,
		fmt.Sprintf("# NOTES FORMAT\n\n"+
			"In your single `<notes>` block, one line per decision, in this exact shape:\n\n"+
			"    kept|revised|dropped -> <which edit> -> <the trajectory moment or base-set "+
			"pattern that decided it, with counts where sets are involved, e.g. 'failed in "+
			"%d/%d base rollouts'>\n\n"+
			"A decision without evidence attached is a decision the next reader cannot audit.",
			maxK, k),
	)
	return _tidy(strings.Join(parts, "\n\n")), nil
}

// ComposeRound composes checkpoint C_t from this round's candidates and every
// earlier round (seq-k). Port of prompts.compose_round.
func ComposeRound(bp model.BenchPrompts, surface any, t, k int) (string, error) {
	st, err := _st(surface)
	if err != nil {
		return "", err
	}
	final := t >= k
	have := "# WHAT YOU HAVE\n\n" +
		"The rollouts under the unmodified harness (the shared evidence, which does not change " +
		"between rounds), this round's INV and DOM candidates with their rollouts, and every " +
		"earlier round's candidates, checkpoints and trajectories. The previous checkpoint's " +
		"own rollout is this round's on-policy evidence: it shows what the harness you are " +
		"editing actually does."
	if t == 1 {
		have += "\n\nThis is the FIRST round, so the only evidence is the base rollouts and this " +
			"round's two candidates."
	}
	job := "# YOUR JOB\n\n"
	if final {
		job += "Compose THE FINAL harness, from the WHOLE history rather than just this round.\n"
	} else {
		job += fmt.Sprintf("Compose checkpoint %d, which the next round will build on.\n", t)
	}
	job += "All of these are valid:\n" +
		"- MERGE across rounds -- including a candidate REJECTED earlier, if a later rollout " +
		"now argues for it.\n" +
		"- REPRODUCE an earlier checkpoint verbatim, if that state was simply the best one " +
		"and later rounds drifted away from it.\n" +
		"- ADOPT this round's best candidate.\n" +
		"- KEEP_BASE.\n\n" +
		_KEEP_BASE +
		"\n\nHere `KEEP_BASE` means keep the CURRENT checkpoint in `context/harness/` " +
		"unchanged; it does not restore the original harness. In `<notes>`, identify which " +
		"rounds' edits survive and which were dropped or restored."
	return _tidy(strings.Join([]string{
		fmt.Sprintf("You are composing checkpoint %d of %d in a sequential adaptation loop.", t, k),
		_work(bp),
		_lens(bp),
		have,
		job,
		ANSWER_FREE,
		EVIDENCE_BOUNDARY,
		st.surfaceMD,
	}, "\n\n")), nil
}

// _checks is what correctness means for THIS artifact family; empty when the
// adapter says nothing. Port of prompts._checks.
func _checks(bp model.BenchPrompts) string {
	body := strings.TrimSpace(bp.SelectionChecks)
	if body == "" {
		return ""
	}
	return "# WHAT CORRECTNESS MEANS FOR THIS WORK\n\n" + body
}

// Select builds the blind-selection prompt over candidate outputs,
// substrate-free. poolKind picks the anonymity block ("mixed" or "finals");
// assetsNote names any per-candidate rendered evidence selection copied. Port
// of prompts.select.
func Select(bp model.BenchPrompts, n int, poolKind, assetsNote string) (string, error) {
	if poolKind != "mixed" && poolKind != "finals" {
		return "", fmt.Errorf("unknown pool_kind %s; expected 'mixed' or 'finals'", pyRepr(poolKind))
	}
	if bp.PromptPack == "tts" {
		return _ttsSelect(bp, n, poolKind, assetsNote), nil
	}
	pool := POOL_FINALS_SELECT
	if poolKind == "mixed" {
		pool = POOL_MIXED_SELECT
	}
	looking := "# WHAT YOU ARE LOOKING AT\n\n" +
		"    context/task.md              the request, verbatim\n" +
		"    context/source/             the material the work was done from\n" +
		fmt.Sprintf("    context/candidates/<id>.md  what that run PRODUCED -- the "+
			"%s, rendered\n", bp.DeliverableWord) + assetsNote + "\n" +
		"You are choosing between ARTIFACTS. You are not told how any of them was produced and " +
		"you cannot see the runs that made them, so judge each one on what it is, against the " +
		"request and the source -- never on how impressive or thorough it sounds."
	lead := ""
	if strings.TrimSpace(bp.SelectionLead) != "" {
		lead = "0. " + strings.TrimSpace(bp.SelectionLead) + "\n\n"
	}
	conformance := CONFORMANCE_BLOCK
	if bp.SelectionConformance == "value_only" {
		conformance = ""
	}
	valueTail := VALUE_TAIL
	if bp.SelectionConformance == "full" {
		valueTail = ""
	}
	decide := "# HOW TO DECIDE, IN THIS ORDER\n\n" +
		lead +
		fmt.Sprintf("1. DELIVERY. Is every %s named by the instructions present, at the "+
			"requested path, in the requested form, with every named part?\n\n", bp.DeliverableWord) +
		conformance +
		"3. FIDELITY. CHECK THE CLAIMS AGAINST `context/source/`, which holds the material the " +
		"work was done from. Open it and verify the facts, data, names, figures and constraints " +
		"a candidate asserts -- do not take its word for them, and do not settle for whether it " +
		"sounds authoritative. Reject invented specifics. Where candidates disagree, the source " +
		"decides it; where the source is silent, prefer the candidate that says so over the one " +
		"that fills the gap confidently.\n\n" +
		"4. INTERNAL CONSISTENCY. Does the artifact agree with itself? Totals that match their " +
		"rows, figures that agree between a summary and the table it summarises, " +
		"cross-references that resolve, counts that match the number of items actually present. " +
		"A number that contradicts another number in the same artifact is a defect even when you " +
		"cannot tell which one is wrong.\n\n" +
		"5. OPERATIONAL FITNESS. Is this the right kind of artifact, and can the intended person " +
		"or system actually use, run, open, import or act on it without reconstructing missing " +
		"work? Judge this as the requester's downstream consumer, not as a reviewer wanting to " +
		"be convinced -- an addition that helps a human read the file but breaks an importer is " +
		"a cost, not a benefit.\n\n" +
		"6. FINISH. No placeholders, TODOs, unresolved notes, broken references, empty required " +
		"fields, visibly incomplete sections, or content that does not match its declared format. " +
		"A renderer-truncation marker inserted for this comparison is not a defect in the original " +
		"artifact; judge only what is actually visible.\n\n" +
		valueTail +
		"Length and polish are not merits in themselves. A shorter, correct, complete, " +
		"exactly-shaped answer beats a longer one with a gap or an embellishment."
	return _tidy(strings.Join([]string{
		fmt.Sprintf("You are choosing which of %d candidate answers should be delivered to the person "+
			"who asked for this work.", n),
		_work(bp),
		_lens(bp),
		pool,
		looking,
		decide,
		_checks(bp),
		ANSWER_FREE_SELECT,
		EVIDENCE_BOUNDARY_SELECT,
		"# OUTPUT FORMAT\n\nFirst the reasoning, then the choice as the very last thing:\n\n" +
			"<why>\nAt most 6 lines. Name the criterion that decided it, and the closest runner-up " +
			"with the specific thing that cost it the pick. If you rejected a candidate on " +
			"CONFORMANCE, say which field, column or section.\n</why>\n\n" +
			"```choice\n<the id of the single candidate to submit>\n```",
	}, "\n\n")), nil
}

// Experience builds the two-record prompt: what each harness edit did, then the
// one lesson that transfers. Port of prompts.experience.
func Experience(bp model.BenchPrompts) (string, error) {
	return _tidy(strings.Join([]string{
		"You are reading the complete record of one improvement round: a base harness, the " +
			"edits proposed against it, the executions those edited harnesses produced, and which " +
			"output was finally submitted. Write two things for a library that future work in this " +
			"area reads before it makes its own edits.",
		_work(bp),
		_lens(bp),
		"# THE ADOPTED CANDIDATE IS NOT THE ONLY EVIDENCE\n\n" +
			"Selection compared DELIVERABLES with the harnesses hidden, so the choice says which " +
			"output read best -- not which edit worked. Treat every candidate as evidence. An edit " +
			"that appeared only in a rejected candidate may still be the one that changed behavior " +
			"for the better, and an edit inside the adopted candidate may have contributed nothing " +
			"to why it was adopted. Read the trajectories, not the verdict.",
		"# WHAT EACH EDIT DID\n\n" +
			"Diff every candidate harness against `context/base_harness/`. For each component any " +
			"candidate changed, write one row: the component, what the edit actually changed, the " +
			"observed difference in execution it produced, and a verdict.\n\n" +
			"Verdicts are `helped`, `hurt`, `no observed effect` and `confounded`. Use " +
			"`confounded` -- and prefer it -- whenever a candidate changed several components at " +
			"once and no execution isolates one of them, or when a single rollout is all that " +
			"stands behind the difference. A confounded row is a useful record; an invented " +
			"attribution poisons the library for every later task. Cite the run and the point in " +
			"the trajectory where behavior diverges. If two candidates changed the same component " +
			"in different ways, say which forms were tried and what each produced.",
		"# THE ONE LESSON THAT TRANSFERS\n\n" +
			"Now write at most one durable entry, and only if the edit rows support it.\n\n" +
			"The `cue` describes the SHAPE OF SITUATION the lesson applies to, so it can fire on a " +
			"different matter. Not this task's facts -- the pattern. The `lesson` is the operation " +
			"to perform on a harness, stated so it can be applied and checked, and it must name " +
			"the component it concerns.\n\n" +
			"Too generic is useless ('be thorough'); too specific never fires again ('the fee rose " +
			"to 250 on Jan 1'). Aim between: 'when an instrument performs several sequential acts " +
			"and one of them terminates the actor's own authority, order them so the terminating " +
			"act comes last'.\n\n" +
			"The `evidence` field cites the edit rows the lesson rests on. A lesson resting only " +
			"on `confounded` rows is a guess: narrow it to what the record does show, or decline. " +
			"Adoption alone never establishes that an edit helped or will transfer. If the record " +
			"shows no concrete, reusable execution contrast, write the single line NO_ENTRY in " +
			"place of the <experience> block -- the edit rows are still worth writing.",
		ANSWER_FREE,
		EVIDENCE_BOUNDARY,
		"# OUTPUT FORMAT\n\n" +
			"<edits>\ncomponent: <name as it appears in the harness tree>\n" +
			"candidates: <the labels that carried this edit>\n" +
			"change: <what the edit did>\n" +
			"observed: <the execution difference, and where you saw it>\n" +
			"verdict: <helped|hurt|no observed effect|confounded>\n" +
			"(repeat these five lines for each changed component)\n</edits>\n\n" +
			"<experience>\ncue: <the shape of situation this applies to>\n" +
			"lesson: <the transferable operation, naming the component>\n" +
			"evidence: <the edit rows this rests on, and the execution contrast>\n" +
			"confidence: <high|medium|low, and why>\n</experience>",
	}, "\n\n")), nil
}

// Checks returns what correctness means for this artifact family; empty when
// the adapter says nothing. Port of prompts._checks.
func Checks(bp model.BenchPrompts) string {
	return _checks(bp)
}
