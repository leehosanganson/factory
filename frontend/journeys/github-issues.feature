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

  @githubIssues
  Scenario: Read and start a private GitHub issue when GitHub capitalizes Octo/Gadgets
    Given I am signed in
    And I connect the private gadgets repository
    When I filter the Board to overdue tickets
    And I open GitHub issues from Backlog
    And I import issue 42 from gadgets
    Then I can read its report and queue work from the ticket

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
