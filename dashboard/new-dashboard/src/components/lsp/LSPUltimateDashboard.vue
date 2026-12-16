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

const TEST_CLASS = "com.jetbrains.ls.performanceTest.ultimate.LanguageServerUltimatePerformanceTest"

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
    projects: [`${TEST_CLASS}.findUsages`],
    aliases: ["EelApi in the monorepo"],
  },
  {
    labels: ["completion: Java identifier"],
    measures: [["completion.java.identifier.cold.ms", "completion.java.identifier.warm.ms"]],
    descriptions: ["cold is the first request after typing, warm is the mean of the later requests at the same place"],
    projects: [`${TEST_CLASS}.completion`],
    aliases: ["Run, then timeE, in EditorImpl.java"],
  },
  {
    labels: ["completion: Java call"],
    measures: [["completion.java.call.cold.ms", "completion.java.call.warm.ms"]],
    descriptions: ["cold is the first request after typing, warm is the mean of the later requests at the same place"],
    projects: [`${TEST_CLASS}.completion`],
    aliases: ["new HashMap<>(). and remo in EditorImpl.java"],
  },
  {
    labels: ["completion: Java postfix template"],
    measures: [["completion.java.template.cold.ms", "completion.java.template.warm.ms"]],
    descriptions: ["cold is the first request after typing, warm is the mean of the later requests at the same place"],
    projects: [`${TEST_CLASS}.completion`],
    aliases: ['"1". and var in EditorImpl.java'],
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
