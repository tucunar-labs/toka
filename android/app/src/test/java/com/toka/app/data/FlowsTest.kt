package com.toka.app.data

import com.toka.app.data.model.TemplateDTO
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FlowsTest {

    private fun template(id: String, triggerTemplateId: String? = null) = TemplateDTO(
        id = id,
        name = "Task $id",
        triggerTemplateId = triggerTemplateId
    )

    private fun linearChain(length: Int): List<TemplateDTO> =
        (0 until length).map { index ->
            val trigger = if (index == 0) null else "t${index - 1}"
            template(id = "t$index", triggerTemplateId = trigger)
        }

    @Test
    fun descendantIds_blankRootOrNonPositiveDepth_returnsEmpty() {
        val templates = listOf(
            template("a"),
            template("b", triggerTemplateId = "a")
        )
        assertEquals(emptySet<String>(), descendantIds("", templates))
        assertEquals(emptySet<String>(), descendantIds("   ", templates))
        assertEquals(emptySet<String>(), descendantIds("a", templates, maxDepth = 0))
        assertEquals(emptySet<String>(), descendantIds("a", templates, maxDepth = -5))
        assertEquals(emptySet<String>(), descendantIds("a", emptyList()))
    }

    @Test
    fun descendantIds_branchingDag_deduplicatesAndPreservesBfsOrder() {
        val templates = listOf(
            template("a"),
            template("b", triggerTemplateId = "a"),
            template("c", triggerTemplateId = "a"),
            template("d", triggerTemplateId = "b"),
            template("d", triggerTemplateId = "c"),
            template("e", triggerTemplateId = "d"),
            template("unrelated")
        )
        val result = descendantIds("a", templates)
        assertEquals(listOf("b", "c", "d", "e"), result.toList())
    }

    @Test
    fun descendantIds_ignoresBlankChildIds() {
        val templates = listOf(
            template("a"),
            template("", triggerTemplateId = "a"),
            template("   ", triggerTemplateId = "a"),
            template("b", triggerTemplateId = "a")
        )
        assertEquals(setOf("b"), descendantIds("a", templates))
    }

    @Test
    fun descendantIds_stopsOnCycleBackToRootAndInternalCycle() {
        val rootCycle = listOf(
            template("a", triggerTemplateId = "c"),
            template("b", triggerTemplateId = "a"),
            template("c", triggerTemplateId = "b")
        )
        assertEquals(setOf("b", "c"), descendantIds("a", rootCycle))

        val internalCycle = listOf(
            template("a"),
            template("b", triggerTemplateId = "a"),
            template("c", triggerTemplateId = "b"),
            template("b", triggerTemplateId = "c")
        )
        assertEquals(setOf("b", "c"), descendantIds("a", internalCycle))
    }

    @Test
    fun descendantIds_respectsMaxDepthAndAllowsUnboundedOverride() {
        val chain = linearChain(MAX_FLOW_DEPTH + 8)

        val limited = descendantIds("t0", chain)
        assertEquals(MAX_FLOW_DEPTH, limited.size)
        assertTrue("t$MAX_FLOW_DEPTH" in limited)
        assertFalse("t${MAX_FLOW_DEPTH + 1}" in limited)

        val customDepth = descendantIds("t0", chain, maxDepth = 2)
        assertEquals(setOf("t1", "t2"), customDepth)

        val unbounded = descendantIds("t0", chain, maxDepth = Int.MAX_VALUE)
        assertEquals(MAX_FLOW_DEPTH + 7, unbounded.size)
        assertTrue("t${MAX_FLOW_DEPTH + 7}" in unbounded)
    }

    @Test
    fun wouldCreateCycle_detectsSelfDirectIndirectAndDeepDescendants() {
        val chain = linearChain(MAX_FLOW_DEPTH + 8)
        val lastId = "t${MAX_FLOW_DEPTH + 7}"

        assertTrue(wouldCreateCycle("t0", "t0", chain))
        assertTrue(wouldCreateCycle("t0", "t1", chain))
        assertTrue(wouldCreateCycle("t0", "t5", chain))
        // Must detect cycles even past MAX_FLOW_DEPTH because wouldCreateCycle uses Int.MAX_VALUE.
        assertTrue(wouldCreateCycle("t0", lastId, chain))

        assertFalse(wouldCreateCycle(lastId, "t0", chain))
        assertFalse(wouldCreateCycle("t5", "t2", chain))
        assertFalse(wouldCreateCycle("orphan", "t0", chain))
    }

    @Test
    fun wouldCreateCycle_terminatesWithExistingCycle() {
        val cyclic = listOf(
            template("a", triggerTemplateId = "b"),
            template("b", triggerTemplateId = "a"),
            template("c")
        )
        assertTrue(wouldCreateCycle("a", "b", cyclic))
        assertFalse(wouldCreateCycle("a", "c", cyclic))
    }

    @Test
    fun flowDepth_rootChainMissingAndDanglingTrigger() {
        val templates = listOf(
            template("a"),
            template("b", triggerTemplateId = "a"),
            template("c", triggerTemplateId = "b"),
            template("dangling", triggerTemplateId = "missing")
        )
        assertEquals(0, flowDepth("a", templates))
        assertEquals(1, flowDepth("b", templates))
        assertEquals(2, flowDepth("c", templates))
        assertEquals(0, flowDepth("unknown", templates))
        assertEquals(1, flowDepth("dangling", templates))
    }

    @Test
    fun flowDepth_returnsMaxDepthOnSelfLoopCycleOrOverflow() {
        val selfLoop = listOf(template("a", triggerTemplateId = "a"))
        assertEquals(MAX_FLOW_DEPTH, flowDepth("a", selfLoop))
        assertEquals(5, flowDepth("a", selfLoop, maxDepth = 5))

        val cycle = listOf(
            template("a", triggerTemplateId = "c"),
            template("b", triggerTemplateId = "a"),
            template("c", triggerTemplateId = "b")
        )
        assertEquals(MAX_FLOW_DEPTH, flowDepth("a", cycle))

        val chain = linearChain(MAX_FLOW_DEPTH + 5)
        assertEquals(MAX_FLOW_DEPTH, flowDepth("t${MAX_FLOW_DEPTH + 4}", chain))
        assertEquals(0, flowDepth("t5", chain, maxDepth = 0))
    }
}
