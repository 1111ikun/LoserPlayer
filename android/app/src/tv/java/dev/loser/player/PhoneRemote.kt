package dev.loser.player

import androidx.compose.runtime.Composable

// This variant never enters the handheld controller.
@Composable internal fun PhoneRemote(r:Router)=TVPairing(r)
