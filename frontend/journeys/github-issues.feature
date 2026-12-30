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

  @githubIssues
  Scenario: Answer a question after the report changes on GitHub
    Given I am signed in
    And I connect the private gadgets repository
    When I open GitHub issues from Backlog
    And I import issue 42 from gadgets
    Then I can read its report and queue work from the ticket
    When the agent asks about the date filter
    Then the agent asks "Which month?"
    Given an agent ready to queue GitHub work
    When the reporter changes issue 42 while I type my answer
    Then I see the new month beside the question
    When I press Answer the report gets focus and my draft stays
    And I send the answer again
    Then the answer is queued with the reviewed September report

  @githubIssues
  Scenario: Start again with a corrected report
    Given I am signed in
    And I connect the private gadgets repository
    When I open GitHub issues from Backlog
    And I import issue 42 from gadgets
    Then I can read its report and queue work from the ticket
    When the first run fails and the reporter corrects the month
    Given an agent ready to queue GitHub work
    Then I can start again without sending the old report

  Scenario: Issue intake already made a ticket
    Given a Factory that is ready for work
    And Issue intake already made a ticket for issue 42
    And I am signed in
    When I open GitHub issues from Backlog
    Then issue 42 links to its ticket instead of offering another import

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
