Feature: Find things again
  Everything has one home. A person finds it by typing a word, by looking through a list, or by looking at a picture of the
  project.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the projects "Garden" and "Kitchen"

  Scenario: Find a note by a word in it
    Given the note "Seeds to buy" that says "Tomatoes and basil."
    When I open the Board
    And I search Factory for "tomatoes"
    And I choose the note "Seeds to buy"
    Then the note says "Tomatoes and basil."

  Scenario: See when a note found by its text changed
    Given the note "Seeds to buy" that says "Tomatoes and basil."
    When I open Assets
    And I show "All" and search for "tomatoes"
    Then the list shows when "Seeds to buy" changed

  Scenario: Open a note by its ID
    Given the note "Seeds to buy" that says "Tomatoes and basil."
    When I write down the ID of the note
    And I open the Board
    And I search Factory for that ID
    And I choose the note "Seeds to buy"
    Then the note says "Tomatoes and basil."

  Scenario: Look for a ticket among all assets
    Given the ticket "Buy paint"
    When I open Assets
    Then the list has "Buy paint" and "Welcome"
    When I show only "Tickets"
    Then the list has "Buy paint" but not "Welcome"
    When I show "All" and search for "welcome"
    Then the list has "Welcome" but not "Buy paint"

  Scenario: See how the notes of a project hang together
    Given the note "Seeds to buy" that says "Tomatoes and basil."
    And it links to the note "Welcome"
    When I open the project "Kitchen"
    And I press "Show canvas"
    Then the canvas shows "Seeds to buy" linked to "Welcome"
    When I open "Welcome" on the canvas
    Then "Welcome" is linked from "Seeds to buy"
