{{/*
  srox.isGoRendered $ $objType $objName

  Outputs "true" if the object $objType/$objName is rendered by Go code (operator/internal/resources) instead of
  by the chart template, and nothing otherwise. Templates of resources that have been migrated to Go use this as a
  guard, so that each object comes from exactly one source.

  The operator sets `_goRendered` while the temporary Go rendering mode is enabled for a CR. This helper, and the
  guards, will be removed together with the migrated templates.
   */}}
{{- define "srox.isGoRendered" -}}
{{- $ := index . 0 -}}
{{- $key := printf "%s/%s" (index . 1) (index . 2) -}}
{{- if hasKey (default dict $._rox._goRendered) $key -}}
true
{{- end -}}
{{- end -}}
