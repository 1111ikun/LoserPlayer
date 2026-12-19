package dev.loser.player

import org.junit.Assert.assertEquals
import org.junit.Test

class PadLayoutTest {
    @Test fun responsiveNavigation() {
        assertEquals(PadLayout.Compact,padLayout(true,599))
        assertEquals(PadLayout.Rail,padLayout(true,600))
        assertEquals(PadLayout.Rail,padLayout(true,839))
        assertEquals(PadLayout.Split,padLayout(true,840))
        assertEquals(PadLayout.Compact,padLayout(false,1280))
    }
}
