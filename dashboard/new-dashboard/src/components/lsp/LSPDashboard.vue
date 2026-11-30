<template>
  <DashboardPage
    db-name="perfUnitTests"
    table="report"
    persistent-id="lspDashboard"
    initial-machine="linux-unit-perf-blade"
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
      />
    </section>
  </DashboardPage>
</template>

<script setup lang="ts">
import DashboardPage from "../common/DashboardPage.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import { ChartDefinition, combineCharts } from "../charts/DashboardCharts"

const chartsDeclaration: ChartDefinition[] = [
  {
    labels: ["diagnostics (dummy files)"],
    measures: ["attempt.mean.ms"],
    projects: ["com.jetbrains.ls.lsp.performanceTest.DiagnosticPerformanceTest.huge", "com.jetbrains.ls.lsp.performanceTest.DiagnosticPerformanceTest.tiny"],
  },
  {
    labels: ["diagnostics (real projects)"],
    measures: ["attempt.mean.ms"],
    projects: [
      "com.jetbrains.ls.lsp.performanceTest.PetClinicKotlinPerformanceTest.diagnostics",
      "com.jetbrains.ls.lsp.performanceTest.PetClinicJavaPerformanceTest.diagnostics",
      "com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.diagnostics",
      "com.jetbrains.ls.lsp.performanceTest.DetektPerformanceTest.diagnostics",
    ],
  },
  {
    labels: ["definition"],
    measures: ["attempt.mean.ms"],
    projects: [
      "com.jetbrains.ls.lsp.performanceTest.PetClinicKotlinPerformanceTest.definition",
      "com.jetbrains.ls.lsp.performanceTest.PetClinicJavaPerformanceTest.definition",
      "com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.definition",
      "com.jetbrains.ls.lsp.performanceTest.DetektPerformanceTest.definition",
    ],
  },
  {
    labels: ["completion"],
    measures: ["attempt.mean.ms"],
    projects: ["com.jetbrains.ls.lsp.performanceTest.PetClinicKotlinPerformanceTest.completion", "com.jetbrains.ls.lsp.performanceTest.PetClinicJavaPerformanceTest.completion"],
  },
  {
    labels: ["typing - diagnostics"],
    measures: ["diagnostics.mean.ms"],
    projects: [
      "com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.typing",
      "com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.typingShortFile",
      "com.jetbrains.ls.lsp.performanceTest.DetektPerformanceTest.typing",
    ],
  },
  {
    labels: ["typing - code actions"],
    measures: ["codeActions.mean.ms"],
    projects: [
      "com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.typing",
      "com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.typingShortFile",
      "com.jetbrains.ls.lsp.performanceTest.DetektPerformanceTest.typing",
    ],
  },
  {
    labels: ["typing - completion"],
    measures: ["completion.mean.ms"],
    projects: ["com.jetbrains.ls.lsp.performanceTest.Log4j2PerformanceTest.typingCompletion", "com.jetbrains.ls.lsp.performanceTest.DetektPerformanceTest.typingCompletion"],
  },
]

const charts = combineCharts(chartsDeclaration)
</script>
