// SPDX-License-Identifier: GPL-3.0-or-later

// Which device the firmware in the root is for: what sysctl and the framebuffer report.
// fwprep writes it beside the IOKit registry (/System/Library/Caches/idroid/identity, lines
// of key=value) from the device tree and the root's SystemVersion.plist; a root without
// the file is the phone's (iPhone14,7 on iOS 27.2.1), as every root was before there was one.
#pragma once
#include <cstdint>

namespace idroid::identity {

struct Identity {
  char machine[32] = "iPhone11,8";      // hw.machine, hw.product
  char board[32] = "N841AP";            // hw.model, hw.target
  char target_type[32] = "N841";        // hw.targettype
  char hostname[32] = "iPhone";
  char os_build[32] = "22H401";         // kern.osversion
  char os_version[32] = "18.7.13";       // kern.osproductversion
  char kern_version[192] =
      "Darwin Kernel Version 24.6.0: Wed Oct 15 21:14:36 PDT 2025; root:xnu-11417.140.69.702.20~1/RELEASE_ARM64_T8020";
  uint32_t panel_width = 828, panel_height = 1792, panel_ppi = 326;
};

// Optional phone display for this boot. The dimensions are backing pixels.
bool configure_display(const char* spec);
unsigned display_scale();

// Read once a process, from the root set at start.
const Identity& get();
// Whether the root is a phone's (the firmware iDroid was made for), a watch's, or a Mac's.
bool phone();
bool watch();
bool mac();
// Whether the root's system is iOS, a phone's or an iPad's (iPadOS): what the two have in
// common and a watch's has not (launchd's personas).
bool ios();
// Major OS version parsed from os_version (e.g. 18 for iOS 18.7.2, 27 for iOS 27.2.1).
unsigned os_major();

}  // namespace idroid::identity
