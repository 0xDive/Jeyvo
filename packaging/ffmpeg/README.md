# FFmpeg binary redistribution

Jeyvo's `bundled` release edition distributes the `ffmpeg` and `ffprobe` command-line
binaries as separate executables. The `system` edition does not contain either binary.
The binary packages are acquired on the release runner; **no binaries are checked in**.

The `scripts/fetch_ffmpeg.py` script uses immutable versioned FFmpeg 9.0.2 binary URLs
from [Martin Riedl](https://ffmpeg.martin-riedl.de/) for Linux and macOS, and the
[BtbN FFmpeg-Builds](https://github.com/BtbN/FFmpeg-Builds) release for Windows.
Archives are checked against the SHA-256 published by their respective binary builder
before any executable is staged. The binary format and architecture are also verified.

FFmpeg is free software distributed under LGPL and/or GPL depending on how it was
compiled. Some codec libraries are subject to their own license terms, and some
patent/licensing restrictions may apply in the user's jurisdiction. The bundled edition
contains a license notice and standard GPL/LGPL license texts; users can inspect the
actual build's `ffmpeg -L` and `ffmpeg -buildconf` output. FFmpeg source is available
from https://ffmpeg.org/download.html, and binary providers' build recipes are linked
in the notice. The distributor must verify the full corresponding source and all
applicable redistribution obligations before publishing a public release.

The standard GPL-2.0, GPL-3.0 and LGPL-2.1 texts here accompany the third-party
notice. They are *not* a license for the Jeyvo application itself.
