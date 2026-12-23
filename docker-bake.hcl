variable "GENERAL_IMAGE" {
  default = "runner-runner-general:2.339.1-node24.12.0"
}

target "controller" {
  platforms = ["linux/amd64", "linux/arm64"]
  tags = ["runner-runner:local"]
}

target "linux-runner-base" {
  context = "images/linux"
  platforms = ["linux/amd64", "linux/arm64"]
  tags = ["runner-runner-linux:2.339.1"]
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
  tags = ["runner-runner-android:2.339.1-flutter3.50.1"]
  args = {
    RUNNER_BASE = "runner-base"
  }
  contexts = {
    runner-base = "target:linux-runner-base"
  }
}
