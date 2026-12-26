// Package jobbench ports harness2/benchmarks/jobbench.py: the JobBench adapter —
// tasks, splits, prompts, launcher bodies, deliverables and scores.
//
// Rollouts are addressed by LABEL, not by run directory: the run store is
// dataset-addressed and shared by every setting, so the run_id becomes the label.
//
// # Documented deviations from the Python original
//
//   - The Python module shells out with `["bash", runner]` for the .sh codex
//     runner and `[sys.executable, runner]` for the .py opencode runner. Go has
//     no sys.executable: the .py runner is run with config.JBJudgePython() when
//     that file exists, else with the first "python" on PATH, else a clear error.
//     The .sh runner is run with bash only when bash is on PATH; otherwise a
//     clear error names the missing interpreter.
//   - The PATH prefix added for the runner uses os.PathListSeparator (";" on
//     Windows) instead of Python's hardcoded ":".
//   - run_detached kills the process tree with `taskkill /T /F /PID` on Windows
//     and with a process-group SIGKILL on Unix; Python used os.killpg only.
//   - Relative paths inside extracted deliverables use forward slashes on every
//     OS (docs/PORT_GO.md §4.4); Python used the OS separator.
//   - codex_config_error reads the small TOML subset configure_codex writes
//     (top-level model / model_provider and [model_providers.<name>] base_url)
//     with a line parser, because the Go stdlib has no TOML decoder.
//   - Adapter methods whose Python original raises (Tasks, TaskPrompt,
//     BaseHarness) return the zero value on failure; the *E variants return the
//     error, and Execute/Preflight/Score keep their error results.
//   - The module-level _EXTRACT_CACHE is a mutex-guarded map instead of a dict.
package jobbench

import (
	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// JobBenchBase is JOBBENCH_BASE: the JobBench-wide prompt profile.
var JobBenchBase = model.BenchPrompts{
	Work: "Professional workplace analysis across occupations. The agent receives a mixed workspace " +
		"of data, documents, databases, reference material and instructions, then produces one or " +
		"more immediately usable artifacts such as spreadsheets, reports, reconciliations, plans " +
		"or technical files. Source fidelity, reproducible computation and professional " +
		"conventions all matter; prose alone is not a substitute for a requested file.",
	DomainWord:      "occupational domain",
	DeliverableWord: "work product",
	InvLevers: "- inventory inputs by format and authority; inspect more than the first obvious file and " +
		"record how tables, identifiers and versions relate\n" +
		"- use programmatic extraction and calculation for structured data, preserve intermediate " +
		"counts and assumptions, and reconcile totals before drafting conclusions\n" +
		"- turn the request into an output manifest with exact paths, sheets, columns and " +
		"sections; write viable artifacts early and improve them incrementally\n" +
		"- reopen every produced file with an independent reader and verify non-empty computed " +
		"values, formats, formulas, links and cross-file consistency",
	DomLevers: "- encode the occupation's decision procedure, source hierarchy, calculation method, " +
		"standard deliverable structure and quality-control checks\u2014not a task's names or numbers\n" +
		"- distinguish authoritative inputs from derived data and resolve conflicting sources " +
		"explicitly\n" +
		"- verify standards, regulations, formulas and current reference values from supplied " +
		"material or an authorised source; expose uncertainty when verification is unavailable\n" +
		"- make every recommendation traceable to a calculation, source location or stated " +
		"professional rule",
	Yardstick: "Did the run discover the full workspace, establish source-of-truth relationships, perform " +
		"calculations reproducibly, satisfy the requested schemas and filenames, preserve " +
		"traceability, and reopen the final files rather than trusting that a write succeeded?",
	SelectionChecks: "Prefer the work product that delivers every requested artifact and schema; uses all " +
		"material sources with an explicit hierarchy; shows reproducible calculations and " +
		"denominators; preserves identifiers, units, dates and formulas; supports claims with " +
		"source locations; and can be used or imported directly without filling blanks or " +
		"repairing file structure.",
	SelectionLead: "COVERAGE OF WHAT WAS NAMED. Count what the instructions explicitly ask to be produced, " +
		"computed, stated or explained, and pick the candidate that answers the most of those " +
		"points. A specific value, threshold, category or name that the source supports is worth " +
		"more than a careful statement that the information was unavailable, and material beyond " +
		"what was asked costs nothing here -- an omitted requirement is the failure that matters. " +
		"Verify specifics against `context/source/` and reject the ones it contradicts, but do not " +
		"prefer vagueness merely because a specific is hard to confirm.",
	SelectionConformance: "value_only",
	PromptPack:           "tts",
}

// tableEntry is one key/value row of an ordered lookup table.
type tableEntry struct {
	Key  string
	Text string
}

// JobBenchDomains is JOBBENCH_DOMAINS, in the Python dict's insertion order.
var JobBenchDomains = []tableEntry{
	{"Business / Financial Ops", "DOMAIN LENS \u2014 BUSINESS / FINANCIAL OPERATIONS. Begin with reconciliation and definitions, " +
		"then apply the supplied policy, regulatory or decision rules. Show denominators, periods, " +
		"units, threshold logic and sensitivity; keep recommendations distinct from computed facts."},
	{"Other (Legal\u00b7Sales\u00b7Sci\u00b7Edu)", "DOMAIN LENS \u2014 LEGAL / SALES / SCIENCE / EDUCATION. This grouping is heterogeneous, so the " +
		"profession overlay controls. In every case identify the governing framework, exact output " +
		"convention and source hierarchy before applying a legal, commercial or academic method."},
	{"Office / Admin Support", "DOMAIN LENS \u2014 OFFICE / ADMINISTRATIVE SUPPORT. Preserve systems of record, exact strings, " +
		"templates and formulas. Resolve duplicate entities and conflicting records through an " +
		"explicit precedence rule, then produce an audit trail that another operator can follow."},
	{"Computer / Mathematical", "DOMAIN LENS \u2014 COMPUTER / MATHEMATICAL. Define the population, variables, interfaces or " +
		"system boundary precisely. Use executable calculations or diagnostics, test assumptions " +
		"and edge cases, and report enough intermediate evidence for the result to be reproduced."},
	{"Architecture / Engineering", "DOMAIN LENS \u2014 ARCHITECTURE / ENGINEERING. Track units, geometry, sign conventions, " +
		"operating conditions, safety factors and governing standards. Use the exact supplied " +
		"method and reference data, show intermediate calculations and perform independent " +
		"magnitude and compliance checks."},
	{"Management", "DOMAIN LENS \u2014 MANAGEMENT. Reconcile operational and financial baselines before comparing " +
		"options. Make capacity, cost, risk, dependency and time-horizon assumptions explicit; " +
		"connect recommendations to quantified evidence and an implementable owner or next step."},
	{"Arts / Media", "DOMAIN LENS \u2014 ARTS / MEDIA. Synthesize disparate source material without changing its " +
		"meaning, respect the supplied style or production constraints, separate public-facing " +
		"content from internal notes, and preserve source attribution and transformation " +
		"traceability."},
}

// JobBenchProfessions is JOBBENCH_PROFESSIONS, in the Python dict's insertion order.
var JobBenchProfessions = []tableEntry{
	{"biostatisticians", "PROFESSION LENS \u2014 Define cohort, endpoint and denominator; handle missingness, subgroup " +
		"size, assumptions and sensitivity; make statistical work reproducible and cite supplied " +
		"guidance precisely."},
	{"bookkeeping_accounting_and_auditing_clerks", "PROFESSION LENS \u2014 Preserve ledger identity, period and account treatment; reconcile " +
		"source transactions to control totals; expose unmatched items and keep formulas intact."},
	{"civil_engineers", "PROFESSION LENS \u2014 Preserve geometry, units and item definitions; use supplied design or " +
		"cost standards; show corrections, quantities, assumptions and safety or constructability " +
		"checks."},
	{"computer_and_information_research_scientists", "PROFESSION LENS \u2014 State experimental or model assumptions, data lineage and comparison " +
		"baselines; use reproducible code and distinguish measured behavior from interpretation."},
	{"computer_and_information_systems_managers", "PROFESSION LENS \u2014 Map systems, ownership, dependencies, controls, incidents and cost " +
		"horizons; reconcile inventories before making governance or investment recommendations."},
	{"computer_user_support_specialists", "PROFESSION LENS \u2014 Reproduce the symptom, establish environment and scope, follow evidence " +
		"through logs and configuration, give safe ordered remediation and verify the result."},
	{"court_clerks", "PROFESSION LENS \u2014 Preserve case identity, dates, status vocabulary, fee or filing rules " +
		"and record provenance; use exact schemas and flag unresolved conflicts rather than " +
		"silently normalising them."},
	{"customer_service_representatives", "PROFESSION LENS \u2014 Reconstruct the customer timeline and account state, apply supplied " +
		"policy consistently, quantify usage or charges, and provide an actionable resolution with " +
		"required notices."},
	{"data_entry_keyers", "PROFESSION LENS \u2014 Apply an explicit source precedence, validate codes and required " +
		"fields, resolve duplicates and retain an exception log for every value that cannot be " +
		"reconciled safely."},
	{"financial_managers_branch_or_department", "PROFESSION LENS \u2014 Reconcile balances and classifications, calculate ratios from explicit " +
		"periods and denominators, compare with supplied references and separate observed " +
		"deterioration from forecast risk."},
	{"human_resources_specialists", "PROFESSION LENS \u2014 Apply policy and thresholds consistently across people, preserve " +
		"privacy, distinguish eligibility from recommendation and document the evidence behind " +
		"every classification."},
	{"lawyers", "PROFESSION LENS \u2014 Fix jurisdiction, date, issue and authority hierarchy; state the " +
		"governing rule, apply it to sourced facts, address counterarguments and produce practical " +
		"advice rather than an abstract survey."},
	{"licensing_examiners_and_inspectors", "PROFESSION LENS \u2014 Verify entity identity, eligibility, duplicates, required documents and " +
		"exceptions against the supplied rules; preserve a review trail and route ambiguous cases " +
		"rather than guessing."},
	{"management_analysts", "PROFESSION LENS \u2014 Establish a clean operational baseline, reconcile sources, define each " +
		"metric and comparison group, test constraints and turn findings into quantified " +
		"implementable actions."},
	{"mechanical_engineering_technicians", "PROFESSION LENS \u2014 Preserve signal units, sampling conditions and equipment geometry; " +
		"compute diagnostic frequencies or limits from supplied parameters and distinguish symptom " +
		"from root cause."},
	{"mechanical_engineers", "PROFESSION LENS \u2014 Apply the supplied design method under the correct geometry, material " +
		"and operating conditions; show lookup provenance, intermediate factors, units and " +
		"independent safety checks."},
	{"medical_and_health_services_managers", "PROFESSION LENS \u2014 Reconcile service, payer, staffing and financial definitions; protect " +
		"sensitive information, apply supplied reimbursement or policy rules and show operational " +
		"consequences."},
	{"medical_secretaries", "PROFESSION LENS \u2014 Preserve patient identity, laterality, dates, authorisation and code " +
		"specificity; apply privacy and routing rules, retain exact required language and escalate " +
		"unsafe ambiguity."},
	{"online_merchants", "PROFESSION LENS \u2014 Reconcile catalog and transaction data, define ranking and exclusion " +
		"logic, preserve platform-compatible formatting and connect merchandising actions to " +
		"measured evidence."},
	{"personal_financial_advisors", "PROFESSION LENS \u2014 Reconcile holdings and account types first; make tax, timing and risk " +
		"assumptions explicit; run scenario calculations and avoid applying a strategy where the " +
		"account structure defeats it."},
	{"petroleum_engineers", "PROFESSION LENS \u2014 Normalise well identifiers and time series, preserve units and " +
		"operating context, fit the appropriate supplied physical model and report parameter " +
		"uncertainty and forecast limitations."},
	{"police_fire_and_ambulance_dispatchers", "PROFESSION LENS \u2014 Reconstruct incident chronology and resource state, apply the supplied " +
		"triage and dispatch protocol exactly, preserve canonical incident terms and make " +
		"safety-critical conflicts explicit."},
	{"producers", "PROFESSION LENS \u2014 Reconcile budget, schedule, labour and production constraints; " +
		"distinguish committed from conditional resources and validate that the plan satisfies " +
		"every timing and rest requirement."},
	{"purchasing_agents_except_wholesale_retail_and_farm_products", "PROFESSION LENS \u2014 Normalise quantities and specifications, calculate fully loaded cost " +
		"including conditional freight or installation, test compliance and document award " +
		"trade-offs."},
	{"reporters_and_correspondents", "PROFESSION LENS \u2014 Build a source log, reconcile conflicting datasets, distinguish " +
		"observation from allegation or inference, quantify carefully and preserve " +
		"publication-ready attribution."},
	{"sales_agents_securities_and_commodities", "PROFESSION LENS \u2014 Reconcile trades, accounts, fees and reversals bidirectionally; apply " +
		"supplied suitability and compliance rules with exact thresholds and retain an exception " +
		"trail."},
	{"sales_representatives_wholesale_and_manufacturing_technical_and_scientific_products", "PROFESSION LENS \u2014 Match customer requirements to verified product specifications, " +
		"calculate lifecycle economics on comparable assumptions and separate documented " +
		"capability from sales inference."},
	{"secretaries_and_administrative_assistants_except_legal_medical_and_executive", "PROFESSION LENS \u2014 Preserve directive precedence, calendars, identities and exact template " +
		"language; reconcile records, protect sensitive data and produce an operational handoff " +
		"with unresolved items visible."},
	{"social_science_research_assistants", "PROFESSION LENS \u2014 Define variables and populations, harmonise identifiers and coding, " +
		"document imputation or exclusions, run reproducible analysis and separate association " +
		"from causal claim."},
	{"sociology_teachers_postsecondary", "PROFESSION LENS \u2014 Apply the supplied syllabus and weighting rules exactly, preserve " +
		"transparent calculations, identify intervention cases consistently and write feedback " +
		"grounded in the submitted work."},
	{"statisticians", "PROFESSION LENS \u2014 Define estimand, population and denominator; inspect distributions and " +
		"missingness, use the appropriate model, validate assumptions and provide reproducible " +
		"tables with uncertainty."},
	{"supply_chain_managers", "PROFESSION LENS \u2014 Reconcile demand, inventory, capacity, lanes and time periods; model " +
		"physical constraints and cost scenarios, expose cross-shipping or bottlenecks and assign " +
		"practical next steps."},
	{"technical_writers", "PROFESSION LENS \u2014 Reconcile source, examples, configuration and observed behavior; " +
		"preserve exact interface names, remove internal-only noise, follow the supplied style and " +
		"make transformation decisions traceable."},
	{"training_and_development_specialists", "PROFESSION LENS \u2014 Map audience, competency, risk and learning objective; align content, " +
		"assessment and follow-up measures, apply supplied policy and make the deliverable " +
		"executable by facilitators."},
	{"web_administrators", "PROFESSION LENS \u2014 Establish topology, configuration source of truth and failure timeline; " +
		"validate changes safely, preserve rollback instructions and connect recommendations to " +
		"logs and observable system behavior."},
}
