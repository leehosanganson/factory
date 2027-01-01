@issue-1218
Feature: Wait for GitHub before review
  Scenario: GitHub finishes after the checking agent
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket that Scout passed while GitHub is still running
    Then the ticket says Waiting for GitHub and I cannot approve
    When GitHub passes the required checks
    Then the ticket becomes Ready to review without a press

  @phone
  Scenario: A red GitHub check goes back to the builder
    Given a Factory that is ready for work
    And I am signed in
    When I open a ticket that Scout passed while GitHub is still running
    Then the ticket says Waiting for GitHub and I cannot approve
    When a required check of GitHub turns red
    Then Patch fixes that check without a press
    And I can read the last output of the check
    When the check is red again after the correction
    Then the ticket needs me and names the check
