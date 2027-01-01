Feature: Plan the work ahead
  Dates, goals and work that repeats are in the same place as the work itself.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"

  @phone @issue-1309
  Scenario: See where a goal stands
    Given a garden goal with twelve tickets
    When I open the seed library goal from Goals
    Then I see six of twelve tickets done
    When I open the finished tickets
    And I read the whole goal description
    And I edit the seed library deadline
    And I change the seed library deadline
    And I open the goal actions
    And I close the seed library goal
    Then I can reopen the seed library goal

  Scenario: Put an event and a deadline on the calendar
    Given the ticket "Buy paint" is due today
    When I open the Calendar
    And I add the event "Garden fair" for today
    Then the Calendar shows "Garden fair" and "Buy paint" today

  Scenario: Reach a goal ticket by ticket
    When I set the goal "A garden in May" for "Garden"
    And I write the ticket "Buy seeds" for the goal "A garden in May"
    Then the goal "A garden in May" is at "0 of 1 done"
    When I complete the ticket "Buy seeds"
    Then the goal "A garden in May" is at "1 of 1 done"

  Scenario: Keep an unsaved due date when another tab changes the goal
    When I set the goal "Plant the garden" for "Garden"
    And I enter the goal due date "2031-05-01" without saving
    And I save "2031-05-02" for the same goal in another tab
    And I write the ticket "Buy seeds" for the goal "Plant the garden" in another tab
    Then the open goal shows the ticket "Buy seeds"
    And the goal due date still reads "2031-05-01"

  Scenario: See a ticket arrive while the goal stays open
    When I set the goal "Plant the garden" for "Garden"
    And I write the ticket "Buy seeds" for the goal "Plant the garden" in another tab
    Then the open goal shows the ticket "Buy seeds"

  Scenario: Find a late ticket and finish it
    When I set the goal "Plant the garden" for "Garden"
    And I write the ticket "Buy seeds" for the goal "Plant the garden"
    And I open the ticket "Buy seeds"
    And I set its due date in the past
    Then the Board shows one late ticket "Buy seeds"
    And the goal "Plant the garden" has one late ticket "Buy seeds"
    When I complete the ticket "Buy seeds"
    Then the goal "Plant the garden" is at "1 of 1 done"
    And no tickets are late in this goal

  Scenario: Let an agent plan a rough goal and pick from its proposals
    Given "Sam" is on the team
    When I set the goal "A garden in May" for "Garden"
    And I make "Claude Code" the planner of the goal "A garden in May"
    Then the goal "A garden in May" waits with 3 proposals
    When I add the proposals "Dig the beds" and "Buy the seeds" to the goal "A garden in May"
    Then the goal "A garden in May" has the tickets "Dig the beds" and "Buy the seeds"
    When I open the Board
    And I open the ticket "Dig the beds"
    And I give it to "Sam"
    Then the ticket is with "Sam"

  Scenario: Give someone the same work every weekday
    Given "Sam" is on the team
    When I schedule "Water the plants" in "Garden" for "Sam" every weekday at 9:00
    Then the schedule of "Water the plants" says "Every weekday at 9:00 AM"
    When I run "Water the plants" now
    Then "Sam" finds "Assigned to you: Water the plants" in the Inbox

  Scenario: Give an agent work on a schedule
    When I schedule "Write three ideas" in "Garden" for "Claude Code" every weekday at 9:00
    Then the schedule of "Write three ideas" says "Every weekday at 9:00 AM"
    When I run "Write three ideas" now
    And I open the Board
    And I open the ticket "Write three ideas"
    Then the ticket is with "Claude Code"
    And the agent answers "I wrote a note with three ideas."
    When I keep the result
    Then the ticket is done

  Scenario: Cancel one day of an event that comes back every week
    When I add the event "Market" for every week
    Then the Calendar shows "Market" next week
    When I delete "Market" of next week only
    Then the Calendar does not show "Market" next week
    But the Calendar shows "Market" the week after

  Scenario: Look back on the week and see what comes
    Given the note "Seeds to buy" that says "Order the seeds" for today
    When I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    When I keep the result
    Then the ticket is done
    And the summary of this week has "Write three ideas" under "Finished"
    And the summary of this week has "Order the seeds" under "Coming up"
