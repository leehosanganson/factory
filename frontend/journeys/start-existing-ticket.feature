@issue-1202 @phone
Feature: Choose who checks an existing ticket
  Background:
    Given a computer with two agent setups
    And I am signed in
    When I open Users
    And I add the agent "Tester"
    Then the agent "Tester" is ready

  Scenario: Start an existing Todo ticket with a checker
    When I make the project "Garden"
    And I write the ticket "Write the recipe" with criteria "Name bread" and "Name flour"
    And I open the ticket "Write the recipe"
    And I choose Tester to check and start Claude Code
    Then I see Build, Check and Approve in order

  Scenario: Start an existing Todo ticket without a checker
    When I make the project "Garden"
    And I write the ticket "Write the recipe" with criteria "Name bread" and "Name flour"
    And I open the ticket "Write the recipe"
    Then I can start Claude Code alone with Skip check

  @githubIssues
  Scenario: Start an imported issue with a checker from Backlog
    When I connect the private gadgets repository
    And I open the Board
    And I open GitHub issues from Backlog
    And I import issue 42 from gadgets
    And I choose Tester to check and start Claude Code
    Then I see Build, Check and Approve in order
