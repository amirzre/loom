<script lang="ts">
  let { text }: { text: string } = $props();

  const keywordPattern =
    /(\b(?:SELECT|FROM|WHERE|JOIN|LEFT|RIGHT|ON|AND|OR|INSERT|INTO|VALUES|UPDATE|SET|DELETE|LIMIT|ORDER|BY|GROUP|AS|BEGIN|COMMIT|ROLLBACK|RETURNING|WITH|COUNT|IS|NOT|NULL|ASC|DESC)\b)/gi;

  // Split on keyword boundaries so odd indexes are highlighted keywords.
  const tokens = $derived(text.split(keywordPattern));
</script>

<code class="sql">
  {#each tokens as token, i (i)}<span class:keyword={i % 2 === 1}>{token}</span>{/each}
</code>
