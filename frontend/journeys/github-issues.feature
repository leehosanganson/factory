@phone
Feature: Choose GitHub issues for Backlog
  Scenario: Bring two issues without starting work
    Given a Factory that is ready for work
    And a project with open GitHub issues
    And I am signed in
    When I open GitHub issues from Backlog
    And I read the first issue and select two issues
    And I add the selected issues to Backlog
    Then both GitHub tickets are unassigned in Backlog

  Scenario: GitHub refuses the token
    Given a Factory that is ready for work
    And a project whose GitHub token is refused
    And I am signed in
    When I open GitHub issues from Backlog
    And I read the first issue and select two issues
    And I add the selected issues to Backlog
    Then I see the refused token and can replace it
    When I replace the refused token and retry
    Then both GitHub tickets are unassigned in Backlog
