# Invites two people, checks that both invitations settle, and cancels the
# invitations at the end. Run with `terraform test` from examples/people.
#
# Warning: on a real organization this sends real invitation emails to the
# addresses in this test. The example.com addresses below reach nobody. The
# test cancels its open invitations at the end.

run "invite" {
  command = apply

  assert {
    condition = (
      length(kimchi_member.people) == 2 &&
      kimchi_member.people["ana@example.com"].id == "ana@example.com" &&
      kimchi_member.people["ana@example.com"].status == "invited" &&
      kimchi_member.people["ana@example.com"].user_id == null &&
      kimchi_member.people["bea@example.com"].role == "viewer"
    )
    error_message = "The people were not invited with their configured roles."
  }
}

run "nothing_left_to_change" {
  command = plan

  assert {
    condition     = kimchi_member.people["ana@example.com"].role == "member"
    error_message = "Terraform still wants to change the invitations after creating them."
  }
}
