<template>
  <DashboardPage
    db-name="perfUnitTests"
    table="report"
    persistent-id="lspCompletionDashboard"
    initial-machine="Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
    :charts="charts"
    :with-installer="false"
  >
    <section>
      <GroupProjectsChart
        v-for="chart in charts"
        :key="chart.definition.label"
        :description="chart.definition.description"
        :label="chart.definition.label"
        :measure="chart.definition.measure"
        :projects="chart.projects"
        :aliases="chart.aliases"
      />
    </section>
  </DashboardPage>
</template>

<script setup lang="ts">
import DashboardPage from "../common/DashboardPage.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import { ChartDefinition, combineCharts } from "../charts/DashboardCharts"

const TEST_PACKAGE = "com.jetbrains.ls.performanceTest.ultimate"
// The test moved into LanguageServerUltimatePerformanceTest. The old project keeps the first runs, which did not index the library sources.
const PROJECTS = [
  `${TEST_PACKAGE}.LanguageServerUltimatePerformanceTest.completionSteps`,
  `${TEST_PACKAGE}.LanguageServerUltimateCompletionStepsPerformanceTest.completion`,
]
const ALIASES = ["the monorepo", "the monorepo (old class, no library sources)"]

interface Scenario {
  name: string
  description: string
  steps: string[]
  accept: boolean
}

function stepsOf(word: string): string[] {
  return [...word].map((_, index) => word.slice(0, index + 1))
}

function classSteps(firstLetters: string, rest: string): string[] {
  return [...stepsOf(firstLetters), firstLetters + rest]
}

// The scenarios of LanguageServerUltimatePerformanceTest.completionSteps. A step metric is `<scenario>#<typed>`.
const SCENARIOS: Scenario[] = [
  { name: "javaDot", description: "this. then g, e in a method body of EditorImpl.java", steps: stepsOf(".ge"), accept: false },
  { name: "javaIdent", description: "s, e, t in a method body of EditorImpl.java", steps: stepsOf("set"), accept: false },
  { name: "javaMember", description: "p, r, i at the class member level of EditorImpl.java", steps: stepsOf("pri"), accept: true },
  { name: "javaMemberType", description: "E, d, i at the class member level of EditorImpl.java", steps: stepsOf("Edi"), accept: true },
  { name: "javaTopImport", description: "i, m, p after the imports of EditorImpl.java", steps: stepsOf("imp"), accept: true },
  { name: "javaTopClass", description: "c, l, a after the imports of EditorImpl.java", steps: stepsOf("cla"), accept: true },
  { name: "javaEndClass", description: "c, l, a at the end of EditorImpl.java", steps: stepsOf("cla"), accept: true },
  { name: "javaImport", description: "import com.intellij.openapi.editor. then E, d", steps: stepsOf(".Ed"), accept: true },
  { name: "javaBodyJdkClass", description: "ConcurrentSkipListMap, not imported, in a method body", steps: classSteps("Conc", "urrentSk"), accept: true },
  { name: "javaBodyProjectClass", description: "MultiMap, not imported, in a method body", steps: classSteps("Mult", "iMa"), accept: true },
  { name: "javaMemberJdkClass", description: "ConcurrentSkipListMap, not imported, at the class member level", steps: classSteps("Conc", "urrentSk"), accept: true },
  { name: "javaMemberProjectClass", description: "MultiMap, not imported, at the class member level", steps: classSteps("Mult", "iMa"), accept: true },
  { name: "kotlinDot", description: "this. then g, e in a function body of EditorMarkupModelImpl.kt", steps: stepsOf(".ge"), accept: false },
  { name: "kotlinIdent", description: "s, e, t in a function body of EditorMarkupModelImpl.kt", steps: stepsOf("set"), accept: false },
  { name: "kotlinMember", description: "p, r, i at the class member level of EditorMarkupModelImpl.kt", steps: stepsOf("pri"), accept: true },
  { name: "kotlinMemberType", description: "E, d, i at the class member level of EditorMarkupModelImpl.kt", steps: stepsOf("Edi"), accept: true },
  { name: "kotlinTopFun", description: "f, u, n after the imports of EditorMarkupModelImpl.kt", steps: stepsOf("fun"), accept: true },
  { name: "kotlinTopClass", description: "c, l, a after the imports of EditorMarkupModelImpl.kt", steps: stepsOf("cla"), accept: true },
  { name: "kotlinEndClass", description: "c, l, a at the end of EditorMarkupModelImpl.kt", steps: stepsOf("cla"), accept: true },
  { name: "kotlinImport", description: "import com.intellij.openapi.editor. then E, d", steps: stepsOf(".Ed"), accept: true },
  { name: "kotlinBodyJdkClass", description: "ConcurrentSkipListMap, not imported, in a function body", steps: classSteps("Conc", "urrentSk"), accept: true },
  { name: "kotlinBodyProjectClass", description: "MultiMap, not imported, in a function body", steps: classSteps("Mult", "iMa"), accept: true },
]

const STEP_DESCRIPTION =
  "each line is one typed step: the time from the didChange to the completion response, plus the resolve of the first item; accept is the resolve of the expected item after the last step"

const chartsDeclaration: ChartDefinition[] = [
  ...SCENARIOS.map((scenario) => ({
    labels: [`${scenario.name}: ${scenario.description}`],
    measures: [[...scenario.steps.map((step) => `${scenario.name}#${step}`), ...(scenario.accept ? [`${scenario.name}#accept`] : [])]],
    descriptions: [STEP_DESCRIPTION],
    projects: PROJECTS,
    aliases: ALIASES,
  })),
  ...["java", "kotlin"].map((language) => ({
    labels: [`client requests per scenario, ${language}`],
    measures: [SCENARIOS.filter((scenario) => scenario.name.startsWith(language)).map((scenario) => `${scenario.name}#requests`)],
    descriptions: ["the completion requests that a client sends for the steps of a scenario: a client asks again only after an incomplete list"],
    projects: PROJECTS,
    aliases: ALIASES,
  })),
]

const charts = combineCharts(chartsDeclaration)
</script>
