variable "GENERAL_IMAGE" {
  default = "runrs-runr-general:2.339.1-node24.12.0"
}

target "controller" {
  platforms = ["linux/amd64", "linux/arm64"]
  tags = ["runrs-runr-controller:local"]
}

target "linux-runner-base" {
  context = "images/linux"
  platforms = ["linux/amd64", "linux/arm64"]
  tags = ["runrs-runr-linux:2.339.1"]
}

target "general" {
  context = "."
  dockerfile = "images/linux/general.Dockerfile"
  platforms = ["linux/amd64", "linux/arm64"]
  tags = [GENERAL_IMAGE]
  args = {
    RUNNER_BASE = "runner-base"
  }
  contexts = {
    runner-base = "target:linux-runner-base"
  }
}

target "android" {
  context = "."
  dockerfile = "images/linux/android.Dockerfile"
  platforms = ["linux/amd64"]
  tags = ["runrs-runr-android:2.339.1-flutter3.50.1"]
  args = {
    RUNNER_BASE = "runner-base"
  }
  contexts = {
    runner-base = "target:linux-runner-base"
  }
}

target "cache" {
  dockerfile = "cmd/runrs-runr-cache/Dockerfile"
  platforms = ["linux/amd64", "linux/arm64"]
  tags = ["runrs-runr-cache:local"]
}
