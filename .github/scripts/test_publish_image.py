import os
import shutil
import subprocess
import unittest
from pathlib import Path


@unittest.skipUnless(shutil.which("bash") and shutil.which("jq"), "requires Bash and jq")
class ImageTags(unittest.TestCase):
    def publish(self, channel="dev", owner="", target="controller", head="123456789abc"):
        # Simulate an existing verified index and capture the alias publication.
        script = r"""
        gh() { echo "$HEAD_SHA"; }
        docker() {
          if [[ "$3" == create ]]; then
            printf '%s\n' "${@:4}"
          elif [[ "$4" == --raw && "$5" == "$image:$BUILD_VERSION" ]]; then
            if [[ -z "$OWNER" ]]; then echo 'not found' >&2; return 1; fi
            jq -n --arg owner "$OWNER" '{annotations:{"io.runrs-runr.channel":$owner}}'
          elif [[ "$4" == --raw ]]; then
            jq -n --arg channel "$contract_channel" --arg contract "$contract" '{
              annotations:{"org.opencontainers.image.revision":env.GITHUB_SHA,
                "org.opencontainers.image.version":env.BUILD_VERSION,
                "io.runrs-runr.channel":$channel, "io.runrs-runr.runner.contract":$contract},
              manifests:[{platform:{os:"linux",architecture:"amd64"}},
                         {platform:{os:"linux",architecture:"arm64"}}]}'
          fi
        }
        source .github/scripts/publish_image.sh "$TARGET"
        """
        env = dict(os.environ, GITHUB_REPOSITORY="test/repo", GITHUB_SHA="123456789abc",
                   BUILD_VERSION="0.2.0", IMAGE_TAG=channel, OWNER=owner, HEAD_SHA=head,
                   TARGET=target, PUBLISHED_NOW="true")
        args = subprocess.check_output(["bash", "-c", script], cwd=Path(__file__).resolve().parents[2],
                                       env=env, encoding="utf-8").splitlines()
        return [arg.split(":")[-1] for arg in args if arg != "--tag"]

    def test_numeric_tag_and_separate_channel(self):
        self.assertEqual(self.publish(), ["dev", "0.2.0", "0.2.0-g123456789abc"])
        self.assertEqual(self.publish("latest", "dev"), ["latest", "0.2.0", "0.2.0-g123456789abc-stable"])
        self.assertEqual(self.publish(owner="stable"), ["dev", "0.2.0-g123456789abc"])
        self.assertEqual(self.publish(head="newer"), [])

    def test_cache_has_no_runner_contract(self):
        self.assertEqual(self.publish(target="cache"), ["dev", "0.2.0", "0.2.0-g123456789abc"])
        self.assertEqual(self.publish(owner="stable", target="cache"), ["dev", "0.2.0-g123456789abc"])

    def test_runner_keeps_contract_alias(self):
        tags = self.publish(owner="dev", target="general")
        self.assertEqual(tags[0], "dev")
        self.assertRegex(tags[1], r"^dev-runner-v[0-9]+$")
        self.assertEqual(tags[2:], ["0.2.0", "0.2.0-g123456789abc"])
