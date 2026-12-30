# A template that runs a container image from a registry connected with
# kimchi_image_registry instead of the default image with devkit packages.
resource "kimchi_workspace_template" "app" {
  name  = "app"
  image = "registry.example.com/team/app:1.2"
}
