<!-- SPDX-License-Identifier: AGPL-3.0-only -->
<script setup lang="ts">
import { useData } from 'vitepress';
import { onMounted, ref, watch } from 'vue';

const props = defineProps<{ code: string }>();
const svg = ref('');
const { isDark } = useData();
let renders = 0;

// Mermaid needs the DOM, so it is loaded and run in the browser only.
async function render() {
  const { default: mermaid } = await import('mermaid');
  mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: isDark.value ? 'dark' : 'default' });
  const id = `mermaid-${Math.random().toString(36).slice(2)}-${renders++}`;
  svg.value = (await mermaid.render(id, decodeURIComponent(props.code))).svg;
}
onMounted(render);
watch(isDark, render);
</script>

<template>
  <div class="mermaid" v-html="svg" />
</template>
