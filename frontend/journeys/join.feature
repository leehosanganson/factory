@phone @issue-1263
Feature: Another computer
  Background:
    Given a Factory that is ready for work
    And I sign in at the server’s network address
    And the project "Garden"

  Scenario: Add a computer to Factory
    When I open Compute in Settings
    When I press "Add a computer"
    Then I read "Waiting for the computer…"
    When 15 minutes pass without a connection
    Then the code is too old
    When I press "Get new code"
    And I press "Copy command"
    And I press "Copy code"
    And I use the new code on "mac-mini"
    Then I read "Waiting for mac-mini to start…"
    When I start Factory on "mac-mini"
    Then mac-mini connects with Claude Code ready and Pi needing a login
    When I press "Done" in the window
    Then "mac-mini" is in the list of computers
    When I try to add a computer on a localhost server
    Then I learn that other computers cannot reach it

  Scenario: Remove one of two joined computers
    When I open Compute in Settings
    And I connect "desk" and "shelf" with separate codes
    When I open the computer "desk"
    And I press "Remove computer"
    And I press "Remove"
    Then only shelf can still connect with its key
    When I open the computer "computer"
    Then the shared computer has no removal button
