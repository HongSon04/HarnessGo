package exp

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	defaultGraphMaxNodes = 200
	hardGraphMaxNodes    = 1000
	maxMermaidLabelRunes = 80
	maxDOTLabelRunes     = 100
)

var (
	htmlTagRe        = regexp.MustCompile(`<[^>]*>`)
	multiSpaceRe     = regexp.MustCompile(`\s+`)
	graphEdgeKindOrd = map[string]int{
		"link":       0,
		"supersedes": 1,
	}
)

// GraphOptions configures Store.BuildGraph filtering and node limits.
type GraphOptions struct {
	Domain            string `json:"domain,omitempty"`
	Project           string `json:"project,omitempty"`
	IncludeSuperseded bool   `json:"include_superseded,omitempty"`
	MaxNodes          int    `json:"max_nodes,omitempty"`
}

// GraphNode represents one experience record vertex in an exported graph.
type GraphNode struct {
	Ref        string   `json:"ref"`
	ID         string   `json:"id"`
	Domain     string   `json:"domain"`
	Project    string   `json:"project,omitempty"`
	Cue        string   `json:"cue"`
	Confidence string   `json:"confidence"`
	Status     string   `json:"status,omitempty"`
	Hits       int      `json:"hits,omitempty"`
	Helpful    int      `json:"helpful,omitempty"`
	Stale      int      `json:"stale,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// GraphEdge represents a directed relationship between two exported nodes.
// Kind is either "link" or "supersedes".
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

// GraphData is a deterministic, exportable snapshot of experience relationships.
type GraphData struct {
	Nodes        []GraphNode `json:"nodes"`
	Edges        []GraphEdge `json:"edges"`
	Domains      []string    `json:"domains"`
	TotalRecords int         `json:"total_records"`
}

// BuildGraph builds a deterministic, sorted relationship graph across the
// store, resolving explicit Links (kind="link") and Supersedes/SupersededBy
// (kind="supersedes"). Dangling references, duplicates, and self-loops are
// omitted cleanly.
func (s *Store) BuildGraph(opts GraphOptions) (GraphData, error) {
	if s == nil {
		return GraphData{}, errors.New("store is required")
	}

	maxNodes := opts.MaxNodes
	if maxNodes <= 0 {
		maxNodes = defaultGraphMaxNodes
	} else if maxNodes > hardGraphMaxNodes {
		maxNodes = hardGraphMaxNodes
	}

	filterDomain := strings.TrimSpace(opts.Domain)
	filterProject := strings.TrimSpace(opts.Project)

	var rawRecords []ExperienceRecord
	if filterDomain != "" {
		recs, err := s.ListDomain(filterDomain)
		if err != nil {
			return GraphData{}, err
		}
		rawRecords = recs
	} else {
		domains, err := s.ListDomains()
		if err != nil {
			return GraphData{}, err
		}
		for _, dom := range domains {
			recs, err := s.ListDomain(dom.Domain)
			if err != nil {
				return GraphData{}, err
			}
			rawRecords = append(rawRecords, recs...)
		}
	}

	filtered := make([]ExperienceRecord, 0, len(rawRecords))
	for _, rec := range rawRecords {
		if filterProject != "" && !strings.EqualFold(strings.TrimSpace(rec.Project), filterProject) {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(rec.Status))
		if st == statusArchived {
			continue
		}
		if !opts.IncludeSuperseded && st == statusSuperseded {
			continue
		}
		filtered = append(filtered, rec)
	}

	slices.SortFunc(filtered, func(a, b ExperienceRecord) int {
		if c := cmp.Compare(strings.ToLower(a.Domain), strings.ToLower(b.Domain)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	totalRecords := len(filtered)
	if len(filtered) > maxNodes {
		filtered = filtered[:maxNodes]
	}

	nodes := make([]GraphNode, 0, len(filtered))
	domainSet := make(map[string]struct{})
	byDomainID := make(map[string]string, len(filtered))
	byDirID := make(map[string]string, len(filtered))
	byBareID := make(map[string]string, len(filtered))
	bareIDCount := make(map[string]int, len(filtered))

	for _, rec := range filtered {
		dom := strings.TrimSpace(rec.Domain)
		id := strings.TrimSpace(rec.ID)
		ref := dom + "/" + id
		st := strings.ToLower(strings.TrimSpace(rec.Status))
		if st == "" {
			st = statusActive
		}
		conf := strings.ToLower(strings.TrimSpace(rec.Confidence))
		if conf == "" {
			conf = "medium"
		}
		nodes = append(nodes, GraphNode{
			Ref:        ref,
			ID:         id,
			Domain:     dom,
			Project:    strings.TrimSpace(rec.Project),
			Cue:        rec.Cue,
			Confidence: conf,
			Status:     st,
			Hits:       rec.Hits,
			Helpful:    rec.HelpfulCount,
			Stale:      rec.StaleCount,
			Tags:       cloneStrings(rec.Tags),
		})
		domainSet[dom] = struct{}{}

		domLower := strings.ToLower(dom)
		dirLower := strings.ToLower(DomainDir(dom))
		idLower := strings.ToLower(id)
		byDomainID[domLower+"\x00"+idLower] = ref
		byDirID[dirLower+"\x00"+idLower] = ref
		bareIDCount[idLower]++
		if bareIDCount[idLower] == 1 {
			byBareID[idLower] = ref
		} else {
			delete(byBareID, idLower)
		}
	}

	resolveRef := func(rawRef, fromDomain string) string {
		trimmed := strings.TrimSpace(rawRef)
		if trimmed == "" {
			return ""
		}
		if dom, id, hasSlash := strings.Cut(trimmed, "/"); hasSlash {
			dLow := strings.ToLower(strings.TrimSpace(dom))
			idLow := strings.ToLower(strings.TrimSpace(id))
			if idLow == "" {
				return ""
			}
			if ref, ok := byDomainID[dLow+"\x00"+idLow]; ok {
				return ref
			}
			if ref, ok := byDirID[dLow+"\x00"+idLow]; ok {
				return ref
			}
			if ref, ok := byDirID[strings.ToLower(DomainDir(dom))+"\x00"+idLow]; ok {
				return ref
			}
			return ""
		}
		idLow := strings.ToLower(trimmed)
		fromLow := strings.ToLower(strings.TrimSpace(fromDomain))
		if ref, ok := byDomainID[fromLow+"\x00"+idLow]; ok {
			return ref
		}
		if ref, ok := byBareID[idLow]; ok {
			return ref
		}
		return ""
	}

	type edgeKey struct {
		from string
		to   string
		kind string
	}
	seenEdges := make(map[edgeKey]struct{})
	edges := make([]GraphEdge, 0)
	addEdge := func(from, to, kind string) {
		if from == "" || to == "" || from == to {
			return
		}
		k := edgeKey{from: from, to: to, kind: kind}
		if _, exists := seenEdges[k]; exists {
			return
		}
		seenEdges[k] = struct{}{}
		edges = append(edges, GraphEdge{From: from, To: to, Kind: kind})
	}

	for _, rec := range filtered {
		fromRef := strings.TrimSpace(rec.Domain) + "/" + strings.TrimSpace(rec.ID)
		for _, rawLink := range rec.Links {
			target := resolveRef(rawLink, rec.Domain)
			addEdge(fromRef, target, "link")
		}
		for _, rawSup := range rec.Supersedes {
			target := resolveRef(rawSup, rec.Domain)
			addEdge(fromRef, target, "supersedes")
		}
		if sb := strings.TrimSpace(rec.SupersededBy); sb != "" {
			newer := resolveRef(sb, rec.Domain)
			addEdge(newer, fromRef, "supersedes")
		}
	}

	slices.SortFunc(edges, func(a, b GraphEdge) int {
		if c := cmp.Compare(graphEdgeKindOrd[a.Kind], graphEdgeKindOrd[b.Kind]); c != 0 {
			return c
		}
		if c := cmp.Compare(a.From, b.From); c != 0 {
			return c
		}
		return cmp.Compare(a.To, b.To)
	})

	domains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		domains = append(domains, d)
	}
	slices.SortFunc(domains, func(a, b string) int {
		if c := cmp.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})

	return GraphData{
		Nodes:        nodes,
		Edges:        edges,
		Domains:      domains,
		TotalRecords: totalRecords,
	}, nil
}

// FormatGraphMermaid renders g as a valid flowchart LR Mermaid diagram grouped
// by domain subgraphs with safe alphanumeric IDs and escaped labels.
func FormatGraphMermaid(g GraphData) string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	if len(g.Nodes) == 0 {
		b.WriteString("  empty[\"No experience records\"]\n")
		return b.String()
	}

	nodes, domains, nodeIDs := prepareSortedGraphRender(g)
	byDomain := make(map[string][]GraphNode, len(domains))
	for _, n := range nodes {
		byDomain[n.Domain] = append(byDomain[n.Domain], n)
	}

	for di, dom := range domains {
		domNodes := byDomain[dom]
		if len(domNodes) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  subgraph d%d[\"%s\"]\n", di, escapeMermaidLabel(dom, maxMermaidLabelRunes))
		for _, n := range domNodes {
			label := formatNodeSummary(n, maxMermaidLabelRunes)
			fmt.Fprintf(&b, "    %s[\"%s\"]\n", nodeIDs[n.Ref], escapeMermaidLabel(label, maxMermaidLabelRunes))
		}
		b.WriteString("  end\n")
	}

	edges := cloneAndSortEdges(g.Edges)
	for _, e := range edges {
		fromID, okFrom := nodeIDs[e.From]
		toID, okTo := nodeIDs[e.To]
		if !okFrom || !okTo || fromID == toID {
			continue
		}
		if e.Kind == "supersedes" {
			fmt.Fprintf(&b, "  %s -.->|supersedes| %s\n", fromID, toID)
		} else {
			fmt.Fprintf(&b, "  %s --> %s\n", fromID, toID)
		}
	}
	return b.String()
}

// FormatGraphDOT renders g as a valid Graphviz DOT digraph grouped by domain
// cluster subgraphs with escaped labels.
func FormatGraphDOT(g GraphData) string {
	var b strings.Builder
	b.WriteString("digraph harness2 {\n")
	b.WriteString("  rankdir=LR;\n")
	if len(g.Nodes) == 0 {
		b.WriteString("}\n")
		return b.String()
	}
	b.WriteString("  node [shape=box];\n")

	nodes, domains, nodeIDs := prepareSortedGraphRender(g)
	byDomain := make(map[string][]GraphNode, len(domains))
	for _, n := range nodes {
		byDomain[n.Domain] = append(byDomain[n.Domain], n)
	}

	for di, dom := range domains {
		domNodes := byDomain[dom]
		if len(domNodes) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  subgraph cluster_%d {\n", di)
		fmt.Fprintf(&b, "    label=\"%s\";\n", escapeDOTLabel(dom, maxDOTLabelRunes))
		for _, n := range domNodes {
			label := formatNodeSummary(n, maxDOTLabelRunes)
			fmt.Fprintf(&b, "    %s [label=\"%s\"];\n", nodeIDs[n.Ref], escapeDOTLabel(label, maxDOTLabelRunes))
		}
		b.WriteString("  }\n")
	}

	edges := cloneAndSortEdges(g.Edges)
	for _, e := range edges {
		fromID, okFrom := nodeIDs[e.From]
		toID, okTo := nodeIDs[e.To]
		if !okFrom || !okTo || fromID == toID {
			continue
		}
		if e.Kind == "supersedes" {
			fmt.Fprintf(&b, "  %s -> %s [style=dashed, label=\"supersedes\"];\n", fromID, toID)
		} else {
			fmt.Fprintf(&b, "  %s -> %s;\n", fromID, toID)
		}
	}
	b.WriteString("}\n")
	return b.String()
}

func prepareSortedGraphRender(g GraphData) ([]GraphNode, []string, map[string]string) {
	nodes := make([]GraphNode, len(g.Nodes))
	copy(nodes, g.Nodes)
	slices.SortFunc(nodes, func(a, b GraphNode) int {
		if c := cmp.Compare(strings.ToLower(a.Domain), strings.ToLower(b.Domain)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return cmp.Compare(a.Ref, b.Ref)
	})

	domainSet := make(map[string]struct{}, len(nodes))
	nodeIDs := make(map[string]string, len(nodes))
	for i, n := range nodes {
		domainSet[n.Domain] = struct{}{}
		nodeIDs[n.Ref] = fmt.Sprintf("n%d", i)
	}
	domains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		domains = append(domains, d)
	}
	slices.SortFunc(domains, func(a, b string) int {
		if c := cmp.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	return nodes, domains, nodeIDs
}

func cloneAndSortEdges(in []GraphEdge) []GraphEdge {
	edges := make([]GraphEdge, len(in))
	copy(edges, in)
	slices.SortFunc(edges, func(a, b GraphEdge) int {
		if c := cmp.Compare(graphEdgeKindOrd[a.Kind], graphEdgeKindOrd[b.Kind]); c != 0 {
			return c
		}
		if c := cmp.Compare(a.From, b.From); c != 0 {
			return c
		}
		return cmp.Compare(a.To, b.To)
	})
	return edges
}

func formatNodeSummary(n GraphNode, maxRunes int) string {
	cue := sanitizePlainSingleLine(n.Cue)
	prefix := sanitizePlainSingleLine(n.ID)
	suffix := ""
	if strings.EqualFold(strings.TrimSpace(n.Status), statusSuperseded) {
		suffix = " (superseded)"
	}
	if prefix == "" {
		return truncateRunes(cue+suffix, maxRunes)
	}
	avail := maxRunes - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix) - 2
	if avail < 12 {
		avail = 12
	}
	return prefix + ": " + truncateRunes(cue, avail) + suffix
}

func sanitizePlainSingleLine(s string) string {
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = strings.Map(func(r rune) rune {
		if r == '<' || r == '>' || r == '\r' || r == '\n' || r == '\t' || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func escapeMermaidLabel(s string, maxRunes int) string {
	clean := truncateRunes(sanitizePlainSingleLine(s), maxRunes)
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"\"", "&quot;",
		"[", "&#91;",
		"]", "&#93;",
		"(", "&#40;",
		")", "&#41;",
		"{", "&#123;",
		"}", "&#125;",
		"|", "&#124;",
		";", "&#59;",
	)
	return replacer.Replace(clean)
}

func escapeDOTLabel(s string, maxRunes int) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	clean = strings.TrimSpace(multiSpaceRe.ReplaceAllString(clean, " "))
	clean = truncateRunes(clean, maxRunes)
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`"`, `\"`,
	)
	return replacer.Replace(clean)
}
