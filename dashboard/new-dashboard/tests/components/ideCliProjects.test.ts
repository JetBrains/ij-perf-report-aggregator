import { describe, expect, it } from "vitest"
import { getNavigationElement, getNewDashboardRoutes } from "../../src/routes"
import { HOOK_AGENTS, IMPORTS, JAVA_GROUPS } from "../../src/components/idecli/ideCliProjects"

describe("IDE CLI projects", () => {
  it("uses all 17 Logback projects on the Java LSP tab", () => {
    const projects = [...IMPORTS.map((item) => item.project), ...JAVA_GROUPS.flatMap((group) => group.projects)]
    const cases = [
      "warmup-cold",
      "warmup-warm",
      "usages",
      "references",
      "definition",
      "implementations",
      "workspace-symbols",
      "file-symbols",
      "tests-for",
      "diagnostics-file",
      "diagnostics-batch",
      "search",
      "find-files",
      "find-symbol",
      "locate",
      "version",
      "get-health",
    ]
    expect(projects.toSorted()).toStrictEqual(cases.map((name) => `idecli/java-logback/${name}`).toSorted())
  })

  it("uses the six hook cases for both agents", () => {
    const cases = ["session-start-cold", "first-event-cold", "pre-tool-use-bash", "pre-tool-use-gradle", "post-tool-use-edit", "stop"]
    expect(HOOK_AGENTS.map((agent) => agent.id)).toStrictEqual(["claude-code", "codex"])
    for (const agent of HOOK_AGENTS) {
      expect(agent.projects).toStrictEqual(cases.map((name) => `idecli/hooks/${agent.id}/${name}`))
    }
  })
})

describe("IDE CLI navigation", () => {
  it("keeps the tests page available to the sidebar without adding a third tab", () => {
    const tabs = getNavigationElement("/idecli/dashboard").children[0].tabs
    expect(tabs.map((tab) => tab.url)).toStrictEqual(["/idecli/dashboard", "/idecli/hooks"])

    const routes = getNewDashboardRoutes().flatMap((parent) => parent.children)
    const tests = routes.find((route) => route.path === "/idecli/tests")
    expect(tests?.props).toMatchObject({ dbName: "perfUnitTests", table: "report", projectFilter: "idecli/%" })
  })
})
