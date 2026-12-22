package com.toka.app.data

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.util.TimeZone
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class DatesTest {

    private fun withTimeZone(id: String, block: () -> Unit) {
        val previous = TimeZone.getDefault()
        TimeZone.setDefault(TimeZone.getTimeZone(id))
        try {
            block()
        } finally {
            TimeZone.setDefault(previous)
        }
    }

    @Test
    fun isoToLocalDate_nullOrMalformed_returnsNull() {
        assertNull(isoToLocalDate(null))
        assertNull(isoToLocalDate(""))
        assertNull(isoToLocalDate("   "))
        assertNull(isoToLocalDate("not-a-date"))
        assertNull(isoToLocalDate("2026-06-15"))
    }

    @Test
    fun isoToLocalDate_utcBounds_returnSameCalendarDateInUtc() {
        withTimeZone("UTC") {
            assertEquals(LocalDate.of(2026, 6, 15), isoToLocalDate("2026-06-15T00:00:00Z"))
            assertEquals(LocalDate.of(2026, 6, 15), isoToLocalDate("2026-06-15T23:59:59Z"))
        }
    }

    @Test
    fun isoToLocalDate_convertsUtcInstantToLocalDay() {
        // 01:00 UTC on Jan 16 is 22:00 on Jan 15 in UTC-3 (e.g., Chile summer time).
        withTimeZone("GMT-03:00") {
            assertEquals(LocalDate.of(2026, 1, 15), isoToLocalDate("2026-01-16T01:00:00Z"))
            assertEquals(LocalDate.of(2026, 1, 16), isoToLocalDate("2026-01-16T03:00:00Z"))
        }

        // 16:00 UTC on Jan 15 is 01:00 on Jan 16 in UTC+9.
        withTimeZone("GMT+09:00") {
            assertEquals(LocalDate.of(2026, 1, 16), isoToLocalDate("2026-01-15T16:00:00Z"))
        }
    }

    @Test
    fun isoToLocalDate_acceptsExplicitOffset() {
        withTimeZone("UTC") {
            assertEquals(LocalDate.of(2026, 1, 16), isoToLocalDate("2026-01-15T22:00:00-03:00"))
        }
    }

    @Test
    fun endOfLocalDay_produces2359InUtcAndLocalOffset() {
        withTimeZone("UTC") {
            assertEquals("2026-06-15T23:59:00Z", endOfLocalDay(LocalDate.of(2026, 6, 15)))
        }

        withTimeZone("GMT-03:00") {
            val iso = endOfLocalDay(LocalDate.of(2026, 1, 15))
            assertEquals("2026-01-16T02:59:00Z", iso)

            val zoned = Instant.parse(iso).atZone(ZoneId.of("GMT-03:00"))
            assertEquals(LocalDate.of(2026, 1, 15), zoned.toLocalDate())
            assertEquals(23, zoned.hour)
            assertEquals(59, zoned.minute)
        }
    }

    @Test
    fun endOfLocalDay_roundTripsThroughIsoToLocalDate() {
        val dates = listOf(
            LocalDate.of(2024, 2, 29),
            LocalDate.of(2026, 1, 15),
            LocalDate.of(2026, 12, 31)
        )
        listOf("UTC", "GMT-03:00", "GMT+09:00").forEach { zoneId ->
            withTimeZone(zoneId) {
                dates.forEach { date ->
                    assertEquals(date, isoToLocalDate(endOfLocalDay(date)))
                }
            }
        }
    }
}
