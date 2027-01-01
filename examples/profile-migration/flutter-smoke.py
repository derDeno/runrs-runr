"""Check Flutter locally without installing an Android SDK or accepting licenses."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
config = json.loads((HERE / "android.json").read_text(encoding="utf-8"))
env = dict(os.environ, CI="true", FLUTTER_SUPPRESS_ANALYTICS="true")
env.pop("RUNRS_ANDROID_LICENSES_APPROVED", None)
env.pop("RUNRS_ANDROID_SDK_URL", None)
env.pop("RUNRS_ANDROID_SDK_SHA256", None)


def expect_block(project, profile, reason):
    result = subprocess.run(["sh", HERE / "android.sh", "apk", profile], cwd=project, env=env,
                            text=True, capture_output=True, timeout=30)
    if not result.returncode or reason not in result.stderr:
        raise RuntimeError(f"Expected {reason!r} for {profile}, got {result.stderr!r}")
    print(f"PASS {profile} blocked: {reason}")


with tempfile.TemporaryDirectory() as tmp:
    app = Path(tmp) / "runrs_pilot"
    flutter = ["flutter", "--no-version-check"]
    subprocess.run([*flutter, "create", "--no-pub", "--platforms=android", app],
                   check=True, env=env, timeout=120)
    subprocess.run([*flutter, "pub", "get"], cwd=app, env=env, check=True, timeout=180)
    subprocess.run(["sh", HERE / "android.sh", "bundle"], cwd=app, env=env, check=True, timeout=300)
    wrapper = app / "android/gradle/wrapper/gradle-wrapper.properties"
    content = wrapper.read_text(encoding="utf-8")
    wrapper.write_text(content + "\ndistributionSha256Sum=" + "0" * 64 + "\n", encoding="utf-8")
    expect_block(app, "rr-android", "Pin the project Gradle distribution SHA-256")
    wrapper.write_text(content + "\ndistributionSha256Sum=" + config["gradleSha256"] + "\n", encoding="utf-8")
    for profile in ["rr-android", "rr-linux-setup"]:
        expect_block(app, profile, "SDK license approval missing")
