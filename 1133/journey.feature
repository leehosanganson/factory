Feature: Follow a goal from the first idea to the next step
  A ticket is work to do. A note, a decision or research is something to keep.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Factory"

  @phone
  Scenario: Choose one step, start it and bring the answer back to the goal
    Given the Board is empty
    And the agents "Product" and "Research" are available for "Factory"
    When I open the Board
    And I choose "New goal"
    And I write "Make Factory feels 10x optimised and reactive to use"
    And I choose "Product" and press "Create & plan"
    Then I see the plan note "A faster Board" with four steps in order
    When I change the first step to cover both devices
    And I pick only "Time three everyday actions"
    And I press "Add 1 ticket"
    Then I see "Time three everyday actions" selected in Backlog
    And the ticket has the edited success criteria and a link to "A faster Board"
    And the other three steps are still in the plan only
    When I move the selection to Todo
    Then the ticket is mine and no agent has started it
    When I confirm "Assign & start" for "Research"
    Then I see "Time three everyday actions" in Working
    When the agent asks "Which devices should I time?"
    And I open the Board
    And I choose "Answer" for "Time three everyday actions"
    And I answer "Test on both devices."
    And I save the answer as a decision
    Then I can open "Test on both devices" from the ticket
    When the agent hands in "Board timings"
    And I open the ticket from Ready to review
    And I check the times for both devices against the success criteria
    And I approve the result
    Then the ticket is done
    When I choose "Back to goal"
    Then I see "1 of 1 done" and three steps left in the plan
    And I can open "A faster Board", "Board timings" and "Test on both devices"
    When I choose "Pick steps"
    Then the first step links to the finished ticket
    And no other ticket has started

  Scenario: Clear the questions before the reviews, then fill Todo
    Given "Show moves straight away" needs my answer for "A faster Board"
    And "Check the recording" is ready for my review for "A faster Board"
    And "Try a slow connection" is in Backlog for "A faster Board"
    And another goal has a ticket that needs me
    When I open the Board
    And I choose the goal of "Show moves straight away" in All goals
    Then I see only that goal's tickets in the lanes and Backlog
    And I see one row above the lanes below the Board title bar
    And that row offers "Answer" for "Show moves straight away"
    When I open that goal
    Then "Show moves straight away" comes first and done tickets come last
    When I open "Show moves straight away" and answer "Keep Retry until I dismiss it."
    Then the next ticket offered is "Check the recording"
    When I open "Check the recording"
    And I compare the recording with the success criteria
    And I save the result as research
    And I approve the result
    Then I can go back to the goal and open the research
    When I return to the filtered Board
    Then there is no waiting row or gap below the title bar
    When I open Backlog
    And I drag "Try a slow connection" to Todo
    Then the ticket is in Todo and nobody has started it

  Scenario: Keep a one-off ticket independent
    Given the project "Factory" is empty
    When I open the project "Factory"
    Then I can start with "New goal" or "New ticket"
    When I write the ticket "Rename the export" without a goal
    And I open the Board
    And I choose "No goal" in All goals
    Then I see "Rename the export" in Todo
    And its card has no goal label or empty line
    And no plan was made

  Scenario: Return unfinished work instead of accepting it
    Given "Show moves straight away" is ready for my review
    When I open the ticket "Show moves straight away"
    And the result has no evidence for "Retry saves once after a failed move."
    And I send the result back with "Please test Retry after a refused save."
    Then the ticket is not done
    And its goal has no new completed ticket

  Scenario: Pick two steps without starting the second
    Given the plan "A faster Board" has four pending steps
    And "Show moves straight away" needs "Time three everyday actions"
    When I expand the first step
    Then nothing is selected
    When I pick the first two steps and press "Add 2 tickets"
    Then both tickets are in Backlog and neither has started
    And only "Time three everyday actions" is selected for the move
    And "Show moves straight away" says which ticket it waits for
    When I move the selection to Todo
    And I confirm "Assign & start" for "Research"
    Then the Working card shows the goal name instead of the project name
    And it has no activity line
    When I approve the result of "Time three everyday actions"
    Then "Show moves straight away" is still in Backlog and ready to move
    And the goal shows "1 of 2 done" and two steps left in the plan

  Scenario: Return to a plan after a question
    Given I created a goal with only a title and chose an agent to plan it
    When the planner asks which action to measure
    Then the goal offers "Answer" before plan review
    When I answer on the planning ticket
    And the planner returns a note and four suggestions
    And I approve the planning result
    Then I can still open "Review plan" from Goals
    And there are no work tickets yet
    When I edit the note and open it from Assets
    Then I see the same edit and four unselected steps

  Scenario: Preserve a finding for the next ticket
    Given two goal tickets and a completed timing study called "Board timings"
    When I link the study from the second ticket
    Then its Mentioned list opens "Board timings"
    And the study links back to that ticket
    And the study appears only once in the goal's Assets

  @phone
  Scenario: Keep the Board small when work is under way
    Given two Working tickets and no decisions for me
    When I open the Board
    Then the lanes follow the title bar without a waiting row
    And I can open This week, refresh the Board and filter by goal
    When one question and two reviews arrive for me
    Then the waiting count is three and the named action is "Answer"
    And I can use the people control to show just those three tickets
    And no card has an action button
