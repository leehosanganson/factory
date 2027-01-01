@phone @issue-1195
Feature: Project memory for an agent I run
  Background:
    Given I am signed in
    And the project "Garden club"
    And I set up my own agent "Clover" for one project

  Scenario: A person connects an agent with Project memory
    When I press "Access"
    And I choose "Project memory" for my agent
    And I press "Get command"
    Then I copy the project instructions
    And my agent has only the three project memory tools
    And my agent cannot write a ticket in "Garden club"
