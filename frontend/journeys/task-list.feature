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
    And only the run details have the instructions that Factory wrote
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

  Scenario: Plan and start three tasks in a new ticket
    When I start a new ticket
    And I plan two searches and my choice and start the ticket
    Then I see Scout taking the first turn or its result
    And "Find hotels" and "Find restaurants" are done in order

  Scenario: Drag a task before another
    Given the ticket "Change the plan"
    When I open the ticket "Change the plan"
    And I add the task "Find hotels" for "Scout"
    And I add the task "Find restaurants" for "Guide" without a wait
    And I drag "Find restaurants" before "Find hotels"
    Then "Find restaurants" stays first when I reload
    And "Find hotels" waits for "Find restaurants"
