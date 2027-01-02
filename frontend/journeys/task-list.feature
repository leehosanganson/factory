@issue-1215 @phone
Feature: Take turns on a ticket
  Background:
    Given a computer with the folder "kitchen" that Factory does not follow yet
    And a computer with two agent setups
    And I am signed in
    When I set up the folder "kitchen" in the settings
    And I press "Done"
    And I name the agent "Scout"
    And I open Users
    And I add the agent "Guide"
    Then the agent "Guide" is ready
    When I open the project "kitchen"

  Scenario: Two searches and my choice
    Given the ticket "Plan a weekend away"
    When I open the ticket "Plan a weekend away"
    And I add the task "Find hotels" for "Scout"
    And I add the task "Find restaurants" for "Guide" without a wait
    And I add the task "Pick our favourites" for "You"
    And I start the tasks
    Then "Find hotels" and "Find restaurants" are done in order
    When I complete my task and finish the ticket
    Then the ticket is done

  Scenario: Retry a failed task
    Given the ticket "Print the menu"
    When I open the ticket "Print the menu"
    And I add the task "Print a copy" for "Scout"
    And I start the tasks
    Then I can retry the failed task and see it finish

  Scenario: A member completes their part without starting an agent
    Given "Sam" is on the team
    And the ticket "Choose a weekend"
    When I open the ticket "Choose a weekend"
    And I add the task "Set dates" for "Sam"
    And I add the task "Find hotels" for "Scout"
    Then "Sam" can complete their task but cannot start the search
    And I see the dates task finish without reloading
