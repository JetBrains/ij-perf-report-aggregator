<template>
  <DashboardPage
    db-name="bazel"
    table="report"
    persistent-id="bazel_plugin_dashboard"
    initial-machine="Linux EC2 M5ad.2xlarge (8 vCPU Xeon, 32 GB)"
    :with-installer="false"
  >
    <section>
      <GroupProjectsChart
        v-for="chart in chartsDeclaration"
        :key="chart.labels.join('')"
        :label="chart.labels[chart.labels.length - 1]"
        :measure="chart.measures"
        :projects="chart.projects"
      />
    </section>

    <Divider title="Sync (FUS)" />

    <section>
      <GroupProjectsChart
        v-for="chart in fusChartsDeclaration"
        :key="chart.label"
        :label="chart.label"
        :measure="chart.measures"
        :projects="chart.projects"
        :value-unit="chart.valueUnit"
      />
    </section>

    <Divider title="C++" />

    <section>
      <GroupProjectsChart
        v-for="chart in cppChartsDeclaration"
        :key="chart.label"
        :label="chart.label"
        :measure="chart.measures"
        :projects="chart.projects"
        :value-unit="chart.valueUnit"
      />
    </section>
  </DashboardPage>
</template>

<script setup lang="ts">
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import DashboardPage from "../common/DashboardPage.vue"
import Divider from "../common/Divider.vue"
import { ValueUnit } from "../common/chart"

const metricsDeclaration = [
  ["Calculating external repository mapping"],
  ["Realizing language aspect files from templates"],
  ["resolve.project.time.ms", "Resolve project"],
  ["building.project.with.aspect.time.ms", "Building project with aspect"],
  ["parsing.aspect.outputs.time.ms", "Parsing aspect outputs"],
  ["discovering.supported.external.rules.time.ms", "Discovering supported external rules"],
  ["select.targets.time.ms", "Select targets"],
  ["Run Gazelle target"],
  ["bsp.sync.project.ms"],
  ["bsp.used.at.exit.mb", "bsp.used.after.sync.mb"],
  ["bsp.used.after.indexing.mb"],
  ["bsp.max.used.memory.mb"],
  ["collect.project.details.ms"],
  ["apply.changes.on.workspace.model.ms"],
  ["replaceprojectmodel.in.apply.on.workspace.model.ms"],
  ["add.bsp.fetched.jdks.ms"],
  ["create.target.id.to.module.entities.map.ms"],
  ["load.modules.ms"],
]

const allProjects = [
  "Abseil C++ (ij)",
  "Bazel (ij)",
  "Bazel-BSP (ij)",
  "BuildBuddy (ij)",
  "Datalore (ij)",
  "gRPC-Java (ij)",
  "Hirschgarten (ij)",
  "Synthetic 1 project (ij)",
  "Synthetic 1000 project (ij)",
  "Synthetic 5000 project (ij)",
  "Synthetic 10000 project (ij)",
  "Synthetic 20000 project (ij)",
]

const cppProjects = ["Abseil C++ (ij)"]

interface BazelCharts {
  labels: string[]
  measures: string[]
  projects: string[]
}

interface LabeledChart {
  label: string
  measures: string[]
  projects: string[]
  valueUnit?: ValueUnit
}

const chartsDeclaration: BazelCharts[] = metricsDeclaration.map((metricGroup) => {
  return {
    labels: metricGroup,
    measures: metricGroup,
    projects: allProjects,
  }
})

// The test publishes the `bazel.sync` FUS events as `fus_bazel.sync.<sync phase>[.<suffix>]`
const sync = "fus_bazel.sync.second_phase"

const fusChartsDeclaration: LabeledChart[] = [
  { label: "Sync", measures: [sync], projects: allProjects },
  { label: "Collect project details", measures: [`${sync}.phase.collect_project_details`], projects: allProjects },
  { label: "Apply project model", measures: [`${sync}.phase.apply_project_model`], projects: allProjects },
  { label: "Java import", measures: [`${sync}.importer.JavaBazelWorkspaceImporter`], projects: allProjects },
  { label: "Resolved targets", measures: [`${sync}.resolved.targets`], projects: allProjects, valueUnit: "counter" },
]

const cppChartsDeclaration: LabeledChart[] = [
  { label: "C++ import", measures: [`${sync}.importer.CcWorkspaceImporter`], projects: cppProjects },
  { label: "Sync and C++ import", measures: [sync, `${sync}.importer.CcWorkspaceImporter`], projects: cppProjects },
  {
    label: "Sync phases of the C++ project",
    measures: [`${sync}.phase.collect_project_details`, `${sync}.phase.apply_project_model`],
    projects: cppProjects,
  },
  {
    label: "Workspace importers of the C++ project",
    measures: [
      `${sync}.importer.CcWorkspaceImporter`,
      `${sync}.importer.JavaBazelWorkspaceImporter`,
      `${sync}.importer.BazelProtoWorkspaceImporter`,
      `${sync}.importer.ScalaBazelWorkspaceImporter`,
    ],
    projects: cppProjects,
  },
  {
    label: "C++ targets",
    measures: [`${sync}.targets.c_c++`, `${sync}.resolved.targets`],
    projects: cppProjects,
    valueUnit: "counter",
  },
  {
    label: "Memory of the C++ project",
    measures: ["bsp.used.after.sync.mb", "bsp.used.after.indexing.mb"],
    projects: cppProjects,
    valueUnit: "counter",
  },
]
</script>
