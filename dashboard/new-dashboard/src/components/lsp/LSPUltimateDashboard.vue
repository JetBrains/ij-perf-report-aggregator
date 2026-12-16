<template>
  <DashboardPage
    db-name="perfUnitTests"
    table="report"
    persistent-id="lspUltimateDashboard"
    initial-machine="Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
    :charts="charts"
    :with-installer="false"
  >
    <section>
      <GroupProjectsChart
        v-for="chart in charts"
        :key="chart.definition.label"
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
const TEST_CLASS = `${TEST_PACKAGE}.LanguageServerUltimatePerformanceTest`

const chartsDeclaration: ChartDefinition[] = [
  {
    labels: ["indexing"],
    measures: ["attempt.mean.ms"],
    descriptions: ["the JPS import and the indexing of the monorepo into an empty index"],
    projects: [`${TEST_CLASS}.indexing`],
    aliases: ["the monorepo"],
  },
  {
    labels: ["cold startup"],
    measures: ["coldStartup.toIndexingStart.ms"],
    descriptions: ["the time from initialize until the server starts to index, in a cold JVM: the start of the server and the JPS import"],
    projects: [`${TEST_CLASS}.indexing`],
    aliases: ["the monorepo"],
  },
  {
    labels: ["hot startup in a warm JVM"],
    measures: [["startup.toFirstNavigation.ms", "startup.firstDefinition.ms"]],
    descriptions: [
      "the time from initialize until the first definition is answered, and the first definition request alone, on an existing index, in the JVM of the indexing test",
    ],
    projects: [`${TEST_CLASS}.hotStartupInWarmJvm`],
    aliases: ["PsiElement in JavaCompletionContributor"],
  },
  {
    labels: ["find usages"],
    measures: [["findUsages.mean.ms", "findUsages.max.ms"]],
    descriptions: ["the mean and the slowest of the measured passes; the slowest is usually the first and cold one"],
    projects: [`${TEST_CLASS}.findUsages`, `${TEST_PACKAGE}.LanguageServerUltimateFindUsagesPerformanceTest.findUsages`],
    aliases: ["EelApi in the monorepo", "EelApi in the monorepo (old class name)"],
  },
  {
    labels: ["completion: Java"],
    measures: [
      [
        "completion.java.identifier.cold.ms",
        "completion.java.identifier.warm.ms",
        "completion.java.call.cold.ms",
        "completion.java.call.warm.ms",
        "completion.java.template.cold.ms",
        "completion.java.template.warm.ms",
      ],
    ],
    descriptions: [
      'identifier: Run, then timeE; call: new HashMap<>(). and remo; template: "1". and var. Cold is the first request after typing, warm is the mean of the later requests at the same place',
    ],
    projects: [`${TEST_CLASS}.completion`],
    aliases: ["EditorImpl.java"],
  },
  {
    labels: ["completion: Kotlin member"],
    measures: [["completion.kotlin.member.cold.ms", "completion.kotlin.member.warm.ms"]],
    descriptions: ["cold is the first request after typing, warm is the mean of the later requests at the same place"],
    projects: [`${TEST_CLASS}.completion`],
    aliases: ["show in ToolWindowManagerImpl.kt"],
  },
]

const charts = combineCharts(chartsDeclaration)
</script>
