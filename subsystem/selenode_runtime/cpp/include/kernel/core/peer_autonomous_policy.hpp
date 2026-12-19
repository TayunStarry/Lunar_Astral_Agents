// include/strata/core/peer_autonomous_policy.hpp - when SNK_PEER_AUTONOMOUS may run (PR 7310 and its review).
//
// The autonomous window has no host in it, so it is only right when:
//   * nothing waits for the adaptive tier's copies to land: with SNK_ADAPT_OVERLAP=1 the host loop that holds a layer's plan back
//     until its copies have landed (AdaptGate) is not in the window, so the window could read half-copied experts.  FORCE does not
//     override this one;
//   * the main card is sm_120: the mode was written and measured there only, and its start never returned on sm_86 and sm_89 pairs
//     (2x RTX 4090, 2x RTX A6000).  SNK_PEER_AUTONOMOUS_FORCE=1 overrides, for testers;
//   * every expert is on one of the two cards: an expert on neither is computed by nobody (stale or zero rows), so the answer would
//     differ.  SNK_PEER_AUTONOMOUS_LOSSY=1 accepts that, on purpose.
// A pure function: no GPU, no OS call; the caller says what it found.
#pragma once

#include <cstdint>

namespace selenode::kernel::core {

enum class PeerAutoVerdict {
    On,               ///< every expert is on a card, main card sm_120, no adaptive overlap
    OnForced,         ///< as On or lossy, on a main card that is not sm_120, because of SNK_PEER_AUTONOMOUS_FORCE=1
    OnLossy,          ///< SNK_PEER_AUTONOMOUS_LOSSY=1: experts on neither card are left out (changes answers)
    OffAdaptOverlap,  ///< SNK_ADAPT_OVERLAP=1 is on: the window would not wait for the adaptive copies
    OffNotSm120,      ///< the main card is not sm_120 (and no FORCE)
    OffSpill,         ///< some experts are on neither card (and no LOSSY)
};

/// `uncovered`: how many (layer, expert) pairs are on neither card; -1: not known (the main card's table is not per layer here: judged as spill).
inline PeerAutoVerdict peer_autonomous_decide(bool adapt_overlap, bool main_sm120, bool force, bool lossy, int64_t uncovered) {
    if (adapt_overlap) return PeerAutoVerdict::OffAdaptOverlap;
    if (!main_sm120 && !force) return PeerAutoVerdict::OffNotSm120;
    if (lossy) return main_sm120 ? PeerAutoVerdict::OnLossy : PeerAutoVerdict::OnForced;
    if (uncovered != 0) return PeerAutoVerdict::OffSpill;
    return main_sm120 ? PeerAutoVerdict::On : PeerAutoVerdict::OnForced;
}

inline bool peer_autonomous_on(PeerAutoVerdict v) {
    return v == PeerAutoVerdict::On || v == PeerAutoVerdict::OnForced || v == PeerAutoVerdict::OnLossy;
}

}  // namespace selenode::kernel::core
