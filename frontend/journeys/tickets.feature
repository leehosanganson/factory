Feature: Tickets from the first idea to done
  A ticket says what has to be done. A person or an agent does the work, and nothing changes in the project before somebody
  keeps the result.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"

  @phone
  Scenario: Read a formatted comment after reopening a ticket
    Given the ticket "Order seeds"
    When I open the ticket "Order seeds"
    And I comment "## Varieties"
    And I reload the ticket
    Then the comment has the heading "Varieties"

  @phone
  Scenario: Come back to the person I chose before sending
    Given "Sam" is on the team
    When I leave the new ticket "Buy seeds" for "Sam" unsent
    And I reload the Board without sending
    And I start a new ticket
    Then the unfinished ticket "Buy seeds" is still for "Sam"
    When I press Control and Enter together
    Then the Board shows "Buy seeds" under "Todo"
    When I open the ticket "Buy seeds"
    Then the ticket is with "Sam"

  @phone
  Scenario: See when a teammate starts a ticket
    Given "Sam" is on the team
    When I write the ticket "Water the herbs" for "Sam"
    And "Sam" starts their ticket "Water the herbs"
    Then the Board shows "Water the herbs" under "Working"
    When "Sam" finishes their ticket
    Then the Board shows "Water the herbs" under "Done"

  Scenario: Make room for the discussion
    When I write the ticket "Plant herbs" with criteria "Buy seeds" and "Water the soil"
    And I open the ticket "Plant herbs"
    And I fold both sides of the full ticket
    And I reload the ticket
    Then the sidebar and the ticket column are still folded
    When I open both sides again
    Then I can see the sidebar names and "Buy seeds"

  @issue-1317
  Scenario: Fold the left bar with the icon at its top
    When I write the ticket "Plant herbs" with criteria "Buy seeds" and "Water the soil"
    And I open the ticket "Plant herbs"
    And I open its full page
    And I point at the icon beside the search
    Then its tip says "Fold sidebar" and stands on one line with the logo
    When I press that icon
    Then the same icon leads the strip, at the same height
    When I reload the ticket
    And I point at the icon that leads the strip
    Then its tip says "Open sidebar" and covers no other icon
    When I press that icon again
    Then the names in the left bar are back

  @issue-1317
  Scenario: Fold the left bar with one key
    When I write the ticket "Plant herbs" with criteria "Buy seeds" and "Water the soil"
    And I open the ticket "Plant herbs"
    And I open its full page
    And I press the key "["
    Then only the icons of the left bar are left
    When I write "[x] Buy seeds" in the comment field
    Then only the icons of the left bar are left
    When I leave the comment field and press "["
    Then the names in the left bar are back
    And the keyboard shortcuts name "[" for "Fold sidebar"
    When I choose "Fold sidebar" in the command menu
    Then only the icons of the left bar are left

  Scenario: Keep track of success criteria
    When I write the ticket "Plant herbs" with criteria "Buy seeds" and "Water the soil"
    And I open the ticket "Plant herbs"
    And I check off "Buy seeds"
    Then the ticket says "1 of 2"
    When I reload the ticket
    Then the ticket says "1 of 2"
    And "Buy seeds" is checked off
    When I read a long discussion to its end
    Then "Water the soil" is still in sight

  @phone
  Scenario: Review the work I start with Start now
    When I ask for "Count the stars"
    Then I am the reviewer on the ticket and the Board

  @phone
  Scenario: Review the work I start on a ticket
    When I write the ticket "Count the stars" for tomorrow
    And I open the ticket "Count the stars"
    And I give it to "Claude Code"
    Then I am the reviewer on the ticket and the Board

  @phone
  Scenario: Undo an assignee, then start the work myself
    Given "Sam" is on the team
    When I write the ticket "Count the stars" for "No one"
    And I open the ticket "Count the stars"
    And I give it to "Sam"
    And I undo the assignee
    And I give it to "Claude Code"
    Then I am the reviewer on the ticket and the Board

  Scenario: Undo cannot replace the person chosen in another tab
    Given "Sam" is on the team
    When I write the ticket "Count the herbs" for "No one"
    And I open the ticket "Count the herbs"
    And I give it to "Sam"
    Then the ticket is with "Sam"
    When I give "Count the herbs" to "Admin" in another tab
    And I try to undo the earlier assignment
    Then the ticket is with "Admin"

  Scenario: Write a ticket for later, then give it to an agent
    When I write the ticket "Write three ideas" for tomorrow
    Then the Board shows "Write three ideas" under "Todo", due tomorrow
    When I open the ticket "Write three ideas"
    And I give it to "Claude Code"
    Then the agent answers "I wrote a note with three ideas."
    And the Board shows "Write three ideas" under "Ready to review"

  Scenario: See what the agent used for a run
    When I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    And Details shows the model and tokens for the run

  Scenario: Send a result back and keep the better one
    When I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    When I send it back with "Make it shorter."
    Then the agent answers "I kept one idea."
    When I keep the result
    Then the ticket is done
    And the note "Hello" in "Garden" says "Bake bread."

  Scenario: Decide again when the list of notes changes
    When I ask for "Write three planting notes"
    Then the agent answers "I wrote three planting notes."
    When I press "Keep 2 pages that can be kept"
    And I create the note "Beans" in another tab
    And I press "Yes, keep the 2 pages"
    Then the ticket says "The changes are different now. Review them again."
    When I press "Keep 1 page that can be kept"
    And I press "Yes, keep the 1 page"
    Then the ticket is done
    And the note "Peas" in "Garden" says "Sow in March."

  @issue-1245 @phone
  Scenario: Read a long note from the agent and keep it from where I am
    When I ask for "Write the sowing calendar"
    Then the agent answers "I wrote the sowing calendar."
    When I read the changes from the first line
    Then Approve is in sight, though the changes go on below
    When I approve once without scrolling
    Then the ticket is done
    And the note "Calendar" in "Garden" says "Week 1: sow a row of beans."

  @issue-1053 @phone
  Scenario: Download a design from an agent's comment
    Given the ticket "Plan the sign"
    When I name the agent "Product"
    And I open the ticket "Plan the sign"
    And I comment "@Product Return the sign design"
    Then the agent answers "Here is the sign."
    And I can download "Sign.fig" from the reply and see it under Changed

  Scenario: Put the work where the team can find it
    Given the ticket "Write the planting guide"
    When I open the project "Garden"
    And I write the ticket "Plan the spring garden" for "No one"
    And I open the ticket "Plan the spring garden"
    And I add "Write the planting guide" to the ticket assets
    Then I see "Write the planting guide" under Mentioned
    When I fold Mentioned
    Then I see only the count under Mentioned
    When I reopen Mentioned
    And I take "Write the planting guide" off this ticket
    And I undo the removal
    Then I see "Write the planting guide" under Mentioned

  Scenario: The agent fails, so I start it again
    When I ask for "Print the menu"
    Then the ticket says "Run failed"
    When I press "Start again"
    Then the agent answers "The menu is printed."
    And the ticket says "Ready to review"

  Scenario: Keep writing while a comment is on its way
    Given the ticket "Buy paint"
    When I open the ticket "Buy paint"
    And the next comment takes a while
    And I comment "Get blue paint"
    Then I read the comment "Get blue paint"
    And the comment says "Sending…"
    And the comment arrives once

  Scenario: Discard a refused comment after another comment arrives
    Given the ticket "Buy paint"
    When I open the ticket "Buy paint"
    And the next comment is refused
    And I comment "Get blue paint"
    Then the comment says "Not sent"
    When I comment "Get green paint"
    Then the comment "Get green paint" is saved
    When I reload the ticket
    Then I see "Get blue paint" before "Get green paint" in the discussion
    When I discard the comment "Get blue paint"
    Then I read the comment "Get green paint"

  Scenario Outline: Retry a comment without losing the words
    Given the ticket "Buy paint"
    When I open the ticket "Buy paint"
    And the next comment is <problem>
    And I comment "Get blue paint"
    Then the comment says "Not sent"
    When I reload the ticket
    Then the comment says "Not sent"
    When I try the comment again
    Then the comment arrives once

    Examples:
      | problem |
      | offline |
      | refused |

  Scenario: Ask an agent something in a comment
    Given the ticket "Buy paint"
    When I open the ticket "Buy paint"
    And I comment "@Claude Code which shop is open?"
    Then the agent answers "The shop by the station."

  @issue-1216
  Scenario: Inspect the agent's proof on the ticket
    When I ask for "Show the Factory icon on a phone"
    Then the agent answers "I checked the icon."
    And I enlarge the picture "Factory icon" and see why "empty.png" was left out

  Scenario: Ask for tickets without sending the result back
    When I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    When I comment "@Claude Code Write the decision down and make the tickets."
    Then the agent answers "I wrote it down and made two tickets."
    And the reply links to "Find a table" and "Paint the sign" under Made
    And I see "Find a table" under Changed
    And I see "Paint the sign" under Changed
    And the Board shows "Write three ideas" under "Ready to review"
    And the Board shows "Find a table" under "Todo"
    And the Board shows "Paint the sign" under "Todo"

  Scenario: An agent writes the decision down and makes the tickets
    Given the ticket "Sell our vegetables"
    When I name the agent "Product"
    And I open the ticket "Sell our vegetables"
    And I comment "@Product yes, build the smallest version. Write the decision down and make the tickets."
    Then the agent answers "I wrote it down and made two tickets."
    And the Board shows "Find a table" under "Todo"
    And the Board shows "Paint the sign" under "Todo"
    When I open the ticket "Sell our vegetables"
    Then I see "Start with one stall" under Changed
    And the answer links to the decision "Start with one stall" by "Product"

  Scenario: An agent knows what the project decided before
    When I ask for "Choose a paint for the shed"
    Then the agent answers "The shed gets sage green."
    When I close the ticket for good
    Then the Board does not show "Choose a paint for the shed" as open work
    When I open the project "Garden"
    And I ask for "Order the paint"
    Then the agent answers "I ordered sage green, as ticket A-"

  Scenario: Stop the agent and tell it to do something else
    Given "Sam" is on the team
    When "Sam" asks for "Count the stars" in "Garden"
    And "Sam" stops the agent and sends "Write three ideas instead."
    Then the agent answers "Sam" with "I wrote a note with three ideas."

  Scenario: Close an interrupted run without starting it again
    When I ask for "Count the stars"
    Then the ticket says "Reading the files"
    When Factory loses touch with the computer
    And I mark the interrupted run for "Count the stars" as stopped in Activity
    Then Activity has no interrupted runs
    When I open the ticket "Count the stars"
    Then the ticket says "Stopped"
    And I can start the ticket again

  Scenario: Stop work that nobody needs any more
    When I ask for "Count the stars"
    Then the ticket says "Working"
    And the ticket says "Reading the files"
    When I cancel "Count the stars" under the recent tickets
    And I open the ticket "Count the stars"
    Then the ticket says "Stopped"
    When I close the ticket for good
    Then the Board does not show "Count the stars" as open work

  Scenario: Use a good ticket again
    When I ask for "Write three ideas"
    Then the agent answers "I wrote a note with three ideas."
    When I save the ticket for reuse as "Ideas"
    And I use the template "Ideas" in "Garden"
    Then the agent answers "I wrote a note with three ideas."
    And the Board shows 2 tickets "Write three ideas" under "Ready to review"

  Scenario: Put a ticket aside and finish it later
    When I save the draft "Write ideas"
    And I open the project "Garden"
    And I open the Board
    And I change the draft "Write ideas" to "Write three ideas" and send it
    Then the Board shows "Write three ideas" under "Ready to review"

  Scenario: See only the work that matters most
    Given the ticket "Buy paint"
    And the ticket "Repair the roof" in "Garden" with high priority and the label "house"
    When I filter the Board by high priority
    Then the Board shows "Repair the roof" but not "Buy paint"
    When I clear the filters and filter by the label "house"
    Then the Board shows "Repair the roof" but not "Buy paint"

  Scenario: Follow a ticket from left to right
    Given the ticket "Water plants"
    Then the Board columns read "Todo, Working, Needs you, Ready to review, Done" from left to right

  Scenario: Undo a move without closing Backlog on a phone
    Given the ticket "Water plants"
    When I put "Water plants" in the phone Backlog sheet
    And I undo the move from the sheet
    Then only "Water plants" is in Todo

  Scenario: Keep an idea in Backlog until it is time to plan it
    Given the tickets "Water plants" and "Buy seeds" in "Garden"
    When I put "Water plants" in Backlog with the keyboard
    Then I see when "Water plants" last changed in Backlog
    Then only "Buy seeds" is in Todo
    When I drag "Water plants" from Backlog above "Buy seeds"
    Then "Water plants" is above "Buy seeds" in Todo
    And that order survives a reload: "Water plants", then "Buy seeds"

  Scenario: Put the first job first without a mouse
    Given the ticket "Water plants"
    And I reach the Board with the keyboard
    When I choose "Add to Todo" with the keyboard
    And I type "Buy seeds" and press Enter
    Then I can type another title straight away
    When I type "Dig beds" and press Enter
    And I press Escape
    And I move to the second ticket in Todo
    And I press Shift and Up together
    Then that ticket is first in Todo
    And I am still on that ticket
    When I press Enter
    And I close the ticket with Escape
    Then I am back on the first ticket in Todo
    And the new order survives a reload

  Scenario: Choose who works on a ticket after a drop
    Given the tickets "Water plants" and "Buy seeds" in "Garden"
    When I drag "Water plants" to Working
    Then I can choose an assignee
    When I press Escape
    Then "Buy seeds" is above "Water plants" in Todo

  Scenario: Put the first job first with the mouse
    Given the tickets "Water plants" and "Buy seeds" in "Garden"
    When I drag "Water plants" above "Buy seeds" and let go halfway with Escape
    Then "Buy seeds" is above "Water plants" in Todo
    When I drag "Water plants" above "Buy seeds"
    Then "Water plants" is above "Buy seeds" in Todo
    And that order survives a reload: "Water plants", then "Buy seeds"

  Scenario: Put the first success criterion first
    When I write the ticket "Plant herbs" with criteria "Water the soil" and "Buy seeds"
    And I open the ticket "Plant herbs"
    And I drag the criterion "Buy seeds" above "Water the soil"
    Then the first criterion is "Buy seeds"
    When I reload the ticket
    Then the first criterion is "Buy seeds"
