terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

resource "kimchi_member" "ana" {
  email = "ana@example.com"
  role  = "member"
}
