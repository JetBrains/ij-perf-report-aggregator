<template>
  <DashboardPage
    db-name="perfintDev"
    :with-installer="false"
    table="webstorm"
    persistent-id="webstorm_dashboard_builtin_vs_next"
    initial-machine="linux-blade-hetzner"
  >
    <template #configurator>
      <ProjectVariantSelect
        :variant-options="variantOptions"
        @update:selected-variants="selectedVariants = $event"
      />
    </template>
    <template
      v-for="group in groups"
      :key="group.measure"
    >
      <Divider :title="group.label" />
      <section
        v-for="(groupOf3, groupOf3index) in groupBy3(group.projects)"
        :key="groupOf3index"
        class="flex gap-x-6 flex-col md:flex-row"
      >
        <div
          v-for="project in groupOf3"
          :key="project"
          class="flex-1 min-w-0"
        >
          <GroupProjectsChart
            :label="project"
            :measure="group.measure"
            :projects="getFilteredProjects(project)"
          />
        </div>
      </section>
    </template>
  </DashboardPage>
</template>

<script setup lang="ts">
import { ref } from "vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import DashboardPage from "../common/DashboardPage.vue"
import Divider from "../common/Divider.vue"
import ProjectVariantSelect from "./ProjectVariantSelect.vue"
import { groupBy3 } from "./utils"

const variantOptions = [
  { label: "Built-in", value: "" },
  { label: "NEXT", value: "NEXT" },
  { label: "SPTE_JS", value: "SPTE_JS" },
  { label: "TSGO_PROXY", value: "TSGO_PROXY" },
  { label: "TSGO_TSKOTLIN", value: "TSGO_TSKOTLIN" },
]

const allProjectVariants = variantOptions.map((option) => option.value)

const selectedVariants = ref<string[]>([])

const getFilteredProjects = (baseProject: string): string[] => {
  if (selectedVariants.value.length === 0) {
    return allProjectVariants.map((variant) => baseProject + variant)
  }
  return selectedVariants.value.map((variant) => baseProject + variant)
}

const groups = [
  {
    label: "Completion",
    measure: "completion",
    projects: [
      "eslint-plugin-jest/completion/types",
      "axios/completion/functions",
      "threejs/completion/Mesh.js",
      "prettier/completion/arrow-function.js",
      "toh-pt6/completion/attribute",
      "toh-pt6/completion/component",
      "react-todo-js/completion/attribute",
      "react-todo-js/completion/component",
      "vkui/completion/component",
      "ring-ui/completion/component",
      "material-ui-react-admin/completion/attribute",
      "material-ui-react-admin/completion/component",
      "vue3-realworld-example-app/completion/Article/attribute",
      "vue3-realworld-example-app/completion/Article/component",
      "npmx-dev/completion/AppFooter/component",
      "npmx-dev/completion/AppFooter/attribute",
      "vue-vben-admin/completion/vben-alert-demo",
      "vue-vben-admin/completion/tool-more",
      "pancake-frontend/completion/component",
      "pancake-frontend/completion/attribute",
      "fp-ts/completion/completion",
      "backstage/completion/completion",
      "backstage/completion/component",
    ],
  },
  {
    label: "FirstCodeAnalysis",
    measure: "firstCodeAnalysis",
    projects: [
      "aws_cdk/localInspection/logging",
      "eslint-plugin-jest/localInspection/misc.ts",
      "allure-js/localInspection/JasmineAllureReporter.ts",
      "axios/localInspection/utils.js",
      "threejs/localInspection/Mesh.js",
      "prettier/localInspection/assignment.js",
      "toh-pt6/localInspection/hero.service.ts",
      "toh-pt6/localInspection/heroes.component.html",
      "react-todo-js/localInspection/App.js",
      "WEB_5976/localInspection/react_mui",
      "material-ui-react-admin/localInspection/PostEdit.tsx",
      "vue3-realworld-example-app/localInspection/EditArticle",
      "npmx-dev/localInspection/AppFooter",
      "vue-vben-admin/localInspection/vben-use-form",
      "pancake-frontend/localInspection/index.tsx",
      "kibana/localInspection/alerts_grouping.tsx",
      "kibana/localInspection/project_navigation.ts",
      "fp-ts/localInspection/eq",
      "backstage/localInspection/UserProfileCard.tsx",
      "typescript/localInspection/checker.ts",
    ],
  },
  {
    label: "Global inspections",
    measure: "globalInspections",
    projects: [
      "eslint-plugin-jest/inspection/whole-project",
      "ring-ui/inspection/src",
      "fleetbot/inspection/src",
      "kibana/inspection/src",
      "allure-js/inspection/whole-project",
      "axios/inspection/",
      "gitlab/inspection/appDir",
      "typescript/inspection/src",
    ],
  },
  {
    label: "Typing",
    measure: "typing",
    projects: [
      "eslint-plugin-jest/typing/eslintPluginJest",
      "axios/typing/axios",
      "threejs/typing/Mesh.js",
      "prettier/typing/assignment.js",
      "toh-pt6/typing/toh-pt6",
      "react-todo-js/typing/react-todo",
      "vue3-realworld-example-app/typing/Profile",
      "npmx-dev/typing/AppFooter",
    ],
  },
  {
    label: "Completion First Element",
    measure: "completion#firstElementShown#mean_value",
    projects: [
      "material-ui-react-admin/completion/attribute",
      "pancake-frontend/completion/component",
      "pancake-frontend/completion/attribute",
      "eslint-plugin-jest/completion/types",
      "axios/completion/functions",
      "threejs/completion/Mesh.js",
      "prettier/completion/arrow-function.js",
      "backstage/completion/completion",
    ],
  },
  {
    label: "Highlighting - remove symbol",
    measure: "typing_EditorBackSpace_duration",
    projects: [
      "material-ui-react-admin/PostEdit.tsxHighlighting",
      "WEB_5976/Card.jsHighlighting",
      "threejs/Mesh.jsHighlighting",
      "prettier/assignment.jsHighlighting",
      "kibana/alerts_grouping.tsxHighlighting",
      "kibana/project_navigation.tsHighlighting",
      "fp-ts/Foldable.tsHighlighting",
      "backstage/UserProfileCard.tsxHighlighting",
    ],
  },
  {
    label: "Highlighting - type symbol",
    measure: "typing_}_duration",
    projects: [
      "material-ui-react-admin/PostEdit.tsxHighlighting",
      "WEB_5976/Card.jsHighlighting",
      "threejs/Mesh.jsHighlighting",
      "prettier/assignment.jsHighlighting",
      "kibana/alerts_grouping.tsxHighlighting",
      "kibana/project_navigation.tsHighlighting",
      "fp-ts/Foldable.tsHighlighting",
      "backstage/UserProfileCard.tsxHighlighting",
    ],
  },
  {
    label: "Find Usages",
    measure: "findUsages",
    projects: ["pancake-frontend/findUsages/Modal.tsx", "backstage/findUsages/types.ts", "kibana/findUsages/navLinks.ts"],
  },
  {
    label: "Indexing",
    measure: "indexingTimeWithoutPauses",
    projects: [
      "aws_cdk/indexing",
      "angular/indexing",
      "eslint-plugin-jest/indexing",
      "dxos/indexing",
      "allure-js/indexing",
      "axios/indexing",
      "toh-pt6/indexing",
      "react-todo-js/indexing",
      "ring-ui/indexing",
      "vkui/indexing",
      "vue3-realworld-example-app/indexing",
      "npmx-dev/indexing",
    ],
  },
]
</script>
