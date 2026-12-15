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

const chartsDeclaration: ChartDefinition[] = [
  {
    labels: ["find usages - mean", "find usages - max"],
    measures: ["findUsages.mean.ms", "findUsages.max.ms"],
    descriptions: ["the mean of the measured passes", "the slowest of the measured passes, usually the first and cold one"],
    projects: [`${TEST_PACKAGE}.LanguageServerUltimateFindUsagesPerformanceTest.findUsages`],
    aliases: ["EelApi in the monorepo"],
  },
]

const charts = combineCharts(chartsDeclaration)
</script>
