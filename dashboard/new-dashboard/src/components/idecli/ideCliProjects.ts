// The projects of the performance lanes of IDE CLI (idecli/docs/performance-tests.md in the IntelliJ monorepo).
// Each case of a lane is one project `idecli/<lane>/<case>` of the database perfUnitTests.

const javaProject = (name: string) => `idecli/java-logback/${name}`

export const IMPORTS = [
  { label: "Cold import", project: javaProject("warmup-cold") },
  { label: "Warm import after restart", project: javaProject("warmup-warm") },
]

export const JAVA_GROUPS = [
  { label: "Navigation", aliases: ["usages", "references", "definition", "implementations", "workspace-symbols", "file-symbols", "tests-for"] },
  { label: "Diagnostics", aliases: ["diagnostics-file", "diagnostics-batch"] },
  { label: "Search", aliases: ["search", "find-files", "find-symbol", "locate"] },
  { label: "Process cost", aliases: ["version", "get-health"] },
].map((group) => ({ ...group, projects: group.aliases.map(javaProject) }))

export const HOOK_CASES = ["session-start-cold", "first-event-cold", "pre-tool-use-bash", "pre-tool-use-gradle", "post-tool-use-edit", "stop"]

export const HOOK_AGENTS = [
  { id: "claude-code", label: "Claude Code" },
  { id: "codex", label: "Codex" },
].map((agent) => ({ ...agent, projects: HOOK_CASES.map((name) => `idecli/hooks/${agent.id}/${name}`) }))

export const MEDIAN = "attempt.median.ms"
export const P95 = "attempt.p95.ms"
export const MEDIAN_US = "attempt.median.us"
export const P95_US = "attempt.p95.us"
