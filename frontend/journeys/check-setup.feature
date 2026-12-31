@phone @issue-1176
Feature: Find the computer that stopped a project check
  Background:
    Given a Factory that is ready for work
    And I am signed in

  Scenario: Follow a missing program to the computer and check the repair
    When I open a ticket where Spruce confirmed a missing program
    Then I see one setup problem and the original cmp log
    When I follow Spruce from the check
    Then Spruce lists missing cmp in the sandbox and the older Go on the host
    When a later check passes with cmp in that sandbox and I reopen Spruce
    Then only the Go warning remains on Spruce
    When I return to the original check
    Then I see one setup problem and the original cmp log

  Scenario: Read the installed and required versions together
    When I open a ticket where Spruce confirmed an older Go
    Then the check shows both Go versions and links to Spruce

  Scenario: A line of output alone does not diagnose a missing program
    When I open a ticket with an unconfirmed command error
    Then the check still counts as failed with its original log
