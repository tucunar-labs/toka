package com.toka.app.data

import com.toka.app.data.model.TemplateDTO

/** Profundidad máxima permitida al encadenar plantillas en un flujo. */
const val MAX_FLOW_DEPTH = 32

/**
 * Plantillas que cuelgan, directa o indirectamente, de [rootId] en un flujo (sin incluir a [rootId]).
 * Indexa por disparador (O(V + E)), ignora ids vacíos y se detiene ante ciclos o al superar [maxDepth].
 */
fun descendantIds(
    rootId: String,
    templates: List<TemplateDTO>,
    maxDepth: Int = MAX_FLOW_DEPTH
): Set<String> {
    if (rootId.isBlank() || maxDepth <= 0) return emptySet()
    val childrenByTrigger = templates.groupBy { it.triggerTemplateId }
    val found = linkedSetOf<String>()
    val pending = ArrayDeque<Pair<String, Int>>()
    pending.addLast(rootId to 0)
    while (pending.isNotEmpty()) {
        val (current, depth) = pending.removeFirst()
        if (depth >= maxDepth) continue
        childrenByTrigger[current].orEmpty().forEach { child ->
            if (child.id.isNotBlank() && child.id != rootId && found.add(child.id)) {
                pending.addLast(child.id to (depth + 1))
            }
        }
    }
    return found
}

/** Indica si hacer que [templateId] dependa de [triggerTemplateId] crearía un ciclo (incluye auto-referencia). */
fun wouldCreateCycle(
    templateId: String,
    triggerTemplateId: String,
    templates: List<TemplateDTO>
): Boolean =
    templateId == triggerTemplateId ||
        triggerTemplateId in descendantIds(templateId, templates, maxDepth = Int.MAX_VALUE)

/**
 * Profundidad de [templateId] dentro de su cadena de disparadores (0 = raíz sin disparador).
 * Ante un ciclo o al alcanzar [maxDepth], devuelve [maxDepth] para evitar bucles infinitos.
 */
fun flowDepth(
    templateId: String,
    templates: List<TemplateDTO>,
    maxDepth: Int = MAX_FLOW_DEPTH
): Int {
    val byId = templates.associateBy { it.id }
    val seen = mutableSetOf(templateId)
    var depth = 0
    var current = byId[templateId]?.triggerTemplateId
    while (current != null && depth < maxDepth) {
        if (!seen.add(current)) return maxDepth
        depth++
        current = byId[current]?.triggerTemplateId
    }
    return depth
}
