"""x265 encode tuning (issue #69, brief in docs/encode-tuning.md).

Steps, each resumable (finished files are kept):

    tune.py scenes     pick three test scenes per source
    tune.py matrix     encode and measure every scene x parameter set x CRF
    tune.py report     write the results table (results.csv)
    tune.py pick       the highest CRF that passes in every scene
    tune.py frames F S CRF...   source and encoded frames of a dark scene

Run it from a folder holding sources.json (film name to path, category and
scene length in seconds), or point TUNE_DIR at one; work/ is made there.
Everything runs at idle CPU and I/O priority: start it with
`chrt --idle 0 ionice -c 3 python3 tune.py ...`. Sources are only read.
"""
import csv
import json
import os
import re
import statistics
import subprocess
import sys
import time
from pathlib import Path

BASE = Path(os.environ.get("TUNE_DIR", ".")).resolve()
WORK = BASE / "work"
SOURCES = BASE / "sources.json"
RESULTS_DIR = WORK / "results"
CRFS = [16, 18, 20, 22, 24]
PARAM_SETS = {
    "A": "aq-mode=3:aq-strength=0.9:deblock=-1,-1:psy-rd=2:psy-rdoq=1:"
         "no-sao=1",
    "B": "tune=grain:aq-mode=3",
}
VMAF_THREADS = 12
STAT_FPS = 2
SKIP_EDGE_SECONDS = 300


def run(command: list[str]) -> subprocess.CompletedProcess:
    """Run a command, return its result; a failure raises with stderr."""
    result = subprocess.run(command, capture_output=True, text=True)
    if result.returncode != 0:
        tail = result.stderr[-1500:]
        raise RuntimeError(f"{' '.join(command[:3])}: {tail}")
    return result


def load_sources() -> dict:
    """The sources to tune on, from sources.json."""
    return json.loads(SOURCES.read_text())


def luma_stats(path: str) -> list[tuple[float, float]]:
    """Per-sample (YAVG, YDIF) of the whole video at STAT_FPS."""
    command = [
        "ffmpeg", "-hide_banner", "-nostats", "-i", path, "-map", "0:v:0",
        "-vf", f"fps={STAT_FPS},scale=480:-2,signalstats,"
        "metadata=print:file=-",
        "-an", "-sn", "-f", "null", "-",
    ]
    result = subprocess.run(command, capture_output=True, text=True)
    averages = [float(v) for v in
                re.findall(r"signalstats\.YAVG=([0-9.]+)", result.stdout)]
    changes = [float(v) for v in
               re.findall(r"signalstats\.YDIF=([0-9.]+)", result.stdout)]
    return list(zip(averages, changes))


def windows(stats: list, seconds: int) -> list[dict]:
    """Every window of `seconds` with its mean and spread of luma."""
    size = seconds * STAT_FPS
    edge = SKIP_EDGE_SECONDS * STAT_FPS
    if len(stats) < 2 * edge + size:
        edge = 0
    found = []
    for start in range(edge, len(stats) - size - edge + 1, STAT_FPS):
        chunk = stats[start:start + size]
        found.append({
            "start": start / STAT_FPS,
            "yavg": statistics.fmean(v for v, _ in chunk),
            "ymin": min(v for v, _ in chunk),
            "ydif": statistics.median(d for _, d in chunk),
        })
    return found


def far_from(found: dict, chosen: list, seconds: int) -> bool:
    """True when the window does not overlap an earlier pick."""
    return all(abs(found["start"] - pick["start"]) >= seconds
               for pick in chosen)


def pick_scenes(stats: list, seconds: int) -> list[dict]:
    """The darkest smooth, the busiest and a typical window."""
    found = windows(stats, seconds)
    median_avg = statistics.median(w["yavg"] for w in found)
    median_dif = statistics.median(w["ydif"] for w in found)
    orders = [
        ("dark", lambda w: w["yavg"] + 40 * w["ydif"],
         lambda w: w["ymin"] >= 20),
        ("busy", lambda w: -w["ydif"], lambda w: w["yavg"] > 30),
        ("normal", lambda w: abs(w["yavg"] - median_avg)
         + 40 * abs(w["ydif"] - median_dif), lambda w: True),
    ]
    chosen: list[dict] = []
    for name, key, allowed in orders:
        for candidate in sorted(filter(allowed, found), key=key):
            if far_from(candidate, chosen, seconds):
                chosen.append({**candidate, "name": name,
                               "seconds": seconds})
                break
    return chosen


def load_scenes() -> dict:
    """The scenes picked so far: scenes.json and scenes-<source>.json."""
    scenes: dict = {}
    for path in sorted(WORK.glob("scenes*.json")):
        scenes.update(json.loads(path.read_text()))
    return scenes


def cmd_scenes(only: str = "") -> None:
    """Pick the scenes of every source (or only one) that has none yet."""
    WORK.mkdir(exist_ok=True)
    scenes = load_scenes()
    for name, source in load_sources().items():
        if name in scenes or only and name != only:
            continue
        print("scanning", name, flush=True)
        stats = luma_stats(source["path"])
        picked = pick_scenes(stats, source["scene_seconds"])
        target = WORK / (f"scenes-{name}.json" if only else "scenes.json")
        target.write_text(json.dumps({name: picked}, indent=2))
        for scene in picked:
            print(" ", scene["name"], scene["start"], round(scene["yavg"]))


def x265_params(name: str, extra: str = "") -> str:
    """The -x265-params string of a parameter set."""
    params = PARAM_SETS[name]
    return f"{params}:{extra}" if extra else params


def encode(source: dict, scene: dict, set_name: str, crf: int,
           out: Path, preset: str = "slow") -> float:
    """Encode one scene; returns frames per second."""
    command = [
        "ffmpeg", "-hide_banner", "-nostats", "-y",
        "-ss", str(scene["start"]), "-t", str(scene["seconds"]),
        "-i", source["path"], "-map", "0:v:0", "-fps_mode", "passthrough",
        "-c:v", "libx265",
        "-preset", preset, "-crf", str(crf), "-pix_fmt", "yuv420p10le",
        "-x265-params", x265_params(set_name) + ":log-level=error",
        "-an", "-sn", str(out),
    ]
    started = time.monotonic()
    run(command)
    frames = frame_count(out)
    return frames / (time.monotonic() - started)


def frame_count(path: Path) -> int:
    """Number of video frames of a file."""
    result = run([
        "ffprobe", "-v", "error", "-select_streams", "v:0", "-count_packets",
        "-show_entries", "stream=nb_read_packets", "-of", "csv=p=0",
        str(path)])
    return int(result.stdout.strip())


def measure(source_path: str, scene: dict, dist: Path, log: Path,
            dist_is_source: bool = False) -> dict:
    """VMAF and CAMBI of dist against the same source scene.

    Frames are paired by number, not by time stamp: the encode's
    millisecond stamps drift from the source's and libvmaf then pairs a
    frame with its neighbour every few frames (VMAF 4 on those)."""
    window = ["-ss", str(scene["start"]), "-t", str(scene["seconds"])]
    first = window + ["-i", source_path] if dist_is_source \
        else ["-i", str(dist)]
    graph = (
        "[0:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[d];"
        "[1:v]setpts=N/FRAME_RATE/TB,format=yuv420p10le[r];"
        "[d][r]libvmaf=model=version=vmaf_v0.6.1:feature=name=cambi:"
        f"n_threads={VMAF_THREADS}:log_fmt=json:log_path={log}"
    )
    run(["ffmpeg", "-hide_banner", "-nostats", *first,
         *window, "-i", source_path, "-lavfi", graph,
         "-fps_mode", "passthrough", "-f", "null", "-"])
    return read_scores(log)


def read_scores(log: Path) -> dict:
    """Mean and 1%-low VMAF, mean and max CAMBI of a libvmaf log."""
    frames = json.loads(log.read_text())["frames"]
    vmaf = sorted(f["metrics"]["vmaf"] for f in frames)
    cambi = [f["metrics"]["cambi"] for f in frames if "cambi" in f["metrics"]]
    return {
        "vmaf_mean": statistics.fmean(vmaf),
        "vmaf_low1": vmaf[max(0, int(len(vmaf) * 0.01) - 1)],
        "cambi_mean": statistics.fmean(cambi),
        "cambi_max": max(cambi),
    }


def result_path(key: str) -> Path:
    """The file one result is kept in: parallel runs never share one."""
    return RESULTS_DIR / (key.replace("/", "_") + ".json")


def load_results() -> dict:
    """What was measured so far."""
    results = {}
    for path in sorted(RESULTS_DIR.glob("*.json")):
        results.update(json.loads(path.read_text()))
    return results


def save_result(key: str, value: dict) -> None:
    """Keep one result."""
    RESULTS_DIR.mkdir(exist_ok=True)
    result_path(key).write_text(json.dumps({key: value}))


def source_banding(name: str, source: dict, scene: dict) -> dict:
    """CAMBI of the source scene alone (source against itself)."""
    log = WORK / f"{name}_{scene['name']}_source.json"
    if not log.exists():
        measure(source["path"], scene, Path(source["path"]), log,
                dist_is_source=True)
    return read_scores(log)


def cmd_matrix(*only: str) -> None:
    """Encode and measure every combination not done yet, for the sources
    that have scenes (and are named, when any is)."""
    scenes = load_scenes()
    results = load_results()
    for name, source in load_sources().items():
        if name not in scenes or only and name not in only:
            continue
        for scene in scenes[name]:
            baseline = source_banding(name, source, scene)
            for set_name in PARAM_SETS:
                for crf in CRFS:
                    key = f"{name}/{scene['name']}/{set_name}/{crf}"
                    if key in results:
                        continue
                    results[key] = one_run(name, source, scene, set_name,
                                           crf, baseline)
                    save_result(key, results[key])
                    print(key, results[key]["size_mb_per_min"],
                          round(results[key]["vmaf_mean"], 2), flush=True)


def one_run(name: str, source: dict, scene: dict, set_name: str, crf: int,
            baseline: dict) -> dict:
    """One encode with its measurements."""
    stem = f"{name}_{scene['name']}_{set_name}_crf{crf}"
    out = WORK / f"{stem}.mkv"
    fps = encode(source, scene, set_name, crf, out)
    scores = measure(source["path"], scene, out, WORK / f"{stem}.json")
    size = out.stat().st_size
    minutes = scene["seconds"] / 60
    out.unlink()  # only the scores are kept; clips come from the winners
    return {
        **scores, "source_cambi_max": baseline["cambi_max"],
        "source_cambi_mean": baseline["cambi_mean"], "fps": fps,
        "size_mb_per_min": size / 1e6 / minutes,
        "kbps": size * 8 / scene["seconds"] / 1000,
    }


def cmd_report() -> None:
    """Write results.csv."""
    results = load_results()
    path = WORK / "results.csv"
    with path.open("w", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(["film", "scene", "set", "crf", "vmaf_mean",
                         "vmaf_low1", "cambi_mean", "cambi_max",
                         "source_cambi_max", "size_mb_per_min", "kbps",
                         "fps"])
        for key, value in results.items():
            film, scene, set_name, crf = key.split("/")
            writer.writerow([film, scene, set_name, crf]
                            + [round(value[field], 3) for field in (
                                "vmaf_mean", "vmaf_low1", "cambi_mean",
                                "cambi_max", "source_cambi_max",
                                "size_mb_per_min", "kbps", "fps")])
    print("wrote", path)


FRAME_NUMBER = 200
BRIGHTEN = "eq=gamma=2.0:brightness=0.1"


def grab_frame(path: Path, scene: dict, out: Path, source: bool) -> None:
    """Frame FRAME_NUMBER of a scene as PNG, plus a brightened copy."""
    window = ["-ss", str(scene["start"]), "-t", str(scene["seconds"])]
    first = window if source else []
    for suffix, extra in (("", ""), ("_bright", BRIGHTEN + ",")):
        run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", *first,
             "-i", str(path), "-vf",
             f"{extra}select=eq(n\\,{FRAME_NUMBER})", "-fps_mode",
             "passthrough", "-frames:v", "1",
             str(out.with_name(out.stem + suffix + ".png"))])


def cmd_frames(film: str, set_name: str, *crfs: str) -> None:
    """Comparison frames of a film's dark scene: source and encodes."""
    source = load_sources()[film]
    scene = next(s for s in load_scenes()[film] if s["name"] == "dark")
    folder = WORK / "frames"
    folder.mkdir(exist_ok=True)
    grab_frame(Path(source["path"]), scene, folder / f"{film}_source.png",
               True)
    for crf in crfs:
        out = WORK / f"{film}_frames_{set_name}_{crf}.mkv"
        encode(source, scene, set_name, int(crf), out)
        grab_frame(out, scene, folder / f"{film}_{set_name}_crf{crf}.png",
                   False)
        out.unlink()


VMAF_MEAN_MIN = 96.0
VMAF_LOW_MIN = 92.0
CAMBI_RISE_MAX = 0.5


def passes(result: dict) -> bool:
    """The brief's pass criteria for one scene's result."""
    return (result["vmaf_mean"] >= VMAF_MEAN_MIN
            and result["vmaf_low1"] >= VMAF_LOW_MIN
            and result["cambi_max"]
            <= result["source_cambi_max"] + CAMBI_RISE_MAX)


def cmd_pick() -> None:
    """The highest CRF that passes in every scene, per film and set."""
    results = load_results()
    films: dict = {}
    for key, value in results.items():
        film, scene, set_name, crf = key.split("/")
        films.setdefault((film, set_name), {}).setdefault(
            int(crf), {})[scene] = value
    for (film, set_name), by_crf in sorted(films.items()):
        scenes = max(len(v) for v in by_crf.values())
        ok = [crf for crf, found in by_crf.items()
              if len(found) == scenes and all(map(passes, found.values()))]
        best = max(ok) if ok else None
        print(film, set_name, "highest passing CRF:", best)
        for crf in sorted(by_crf):
            row = by_crf[crf]
            size = statistics.fmean(r["size_mb_per_min"] for r in row.values())
            worst = min(r["vmaf_mean"] for r in row.values())
            low = min(r["vmaf_low1"] for r in row.values())
            rise = max(r["cambi_max"] - r["source_cambi_max"]
                       for r in row.values())
            print(f"   crf {crf}: {size:6.1f} MB/min  worst vmaf {worst:5.1f}"
                  f"  worst low1 {low:5.1f}  cambi rise {rise:+.2f}")


COMMANDS = {"scenes": cmd_scenes, "matrix": cmd_matrix, "report": cmd_report,
            "pick": cmd_pick, "frames": cmd_frames}

if __name__ == "__main__":
    if len(sys.argv) < 2 or sys.argv[1] not in COMMANDS:
        sys.exit(f"usage: tune.py {'|'.join(COMMANDS)} [source]")
    COMMANDS[sys.argv[1]](*sys.argv[2:])
