#!/usr/bin/env python3
"""Cut a viewing copy of a recorded app E2E test. Requires Xcode and FFmpeg."""

import argparse
import json
import subprocess
import tempfile
from pathlib import Path


def read_json(*command):
    return json.loads(subprocess.check_output(command))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("results", type=Path, help="original IOS_E2E_RESULTS directory")
    parser.add_argument("test_id", help="XCTest identifier, such as 'AppE2ETests/testConnectsAndShowsSessions()'")
    parser.add_argument("--output", type=Path, help="viewing copy path (default: <results>/watch.mp4)")
    args = parser.parse_args()

    recording = args.results / "recording.mp4"
    output = args.output or args.results / "watch.mp4"
    if output.resolve() == recording.resolve():
        parser.error("the viewing copy must have a different path from the full recording")

    activities = read_json(
        "xcrun", "xcresulttool", "get", "test-results", "activities", "--path",
        args.results / "AppE2E.xcresult", "--test-id", args.test_id,
    )["testRuns"][0]["activities"]
    launch = next((step["startTime"] for step in activities if step["title"] == "App launched"), None)
    teardown = next((step["startTime"] for step in activities if step["title"] == "Tear Down"), None)
    if launch is None or teardown is None:
        parser.error("the result must contain the app launch and test teardown activities")

    # simctl creates the recording just before capturing its first frame. Leave
    # room for the app launch and end before teardown returns to the Home Screen.
    origin = recording.stat().st_birthtime
    duration = float(read_json(
        "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "json", recording,
    )["format"]["duration"])
    start = max(0, launch - origin - 3.5)
    end = min(duration, teardown - origin - 0.5)
    if end <= start:
        parser.error("the test activities fall outside the simulator recording")

    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as working:
        clip = Path(working) / "watch.mp4"
        subprocess.run([
            "ffmpeg", "-hide_banner", "-loglevel", "error", "-ss", str(start), "-i", str(recording),
            "-map", "0:v:0", "-vf", f"trim=end={end - start},setpts=PTS-STARTPTS", "-fps_mode", "vfr",
            "-c:v", "libx264", "-preset", "veryfast",
            "-crf", "18", "-threads", "2", "-movflags", "+faststart", str(clip),
        ], check=True)
        clip.replace(output)


if __name__ == "__main__":
    main()
